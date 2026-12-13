package importer

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/memory"
)

type chatGPTConversation struct {
	Title       string                  `json:"title"`
	CurrentNode string                  `json:"current_node"`
	Mapping     map[string]chatGPTNode  `json:"mapping"`
}

type chatGPTNode struct {
	ID      string          `json:"id"`
	Parent  string          `json:"parent"`
	Message *chatGPTMessage `json:"message"`
}

type chatGPTMessage struct {
	Author struct {
		Role string `json:"role"`
		Name string `json:"name"`
	} `json:"author"`
	Recipient string         `json:"recipient"`
	Content   chatGPTContent `json:"content"`
	Metadata  struct {
		UserContextMessageData *struct {
			AboutUserMessage  string `json:"about_user_message"`
			AboutModelMessage string `json:"about_model_message"`
		} `json:"user_context_message_data"`
	} `json:"metadata"`
}

type chatGPTContent struct {
	ContentType          string            `json:"content_type"`
	Parts                []json.RawMessage `json:"parts"`
	UserProfile          string            `json:"user_profile"`
	UserInstructions     string            `json:"user_instructions"`
	Text                 string            `json:"text"`
}

// reconstructActiveChatGPTBranch walks `current_node` parent pointers back to the root,
// returning ONLY messages on the user's visible active branch (ignoring abandoned regenerations).
func reconstructActiveChatGPTBranch(conv chatGPTConversation) []*chatGPTMessage {
	if len(conv.Mapping) == 0 || conv.CurrentNode == "" {
		return nil
	}
	visited := make(map[string]bool, len(conv.Mapping))
	var rev []*chatGPTMessage
	cur := conv.CurrentNode
	for cur != "" && !visited[cur] {
		visited[cur] = true
		node, ok := conv.Mapping[cur]
		if !ok {
			break
		}
		if node.Message != nil {
			rev = append(rev, node.Message)
		}
		cur = node.Parent
	}
	slices.Reverse(rev)
	return rev
}

func decodeContentPartsText(c chatGPTContent) string {
	if strings.TrimSpace(c.Text) != "" {
		return strings.TrimSpace(c.Text)
	}
	var parts []string
	for _, raw := range c.Parts {
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		}
	}
	return strings.Join(parts, "\n")
}

func extractChatGPTCustomInstructions(msg *chatGPTMessage) []CandidateNote {
	var out []CandidateNote
	add := func(blob string) {
		if strings.TrimSpace(blob) != "" {
			out = append(out, ParsePlainTextNotesWithSource(blob, memory.PersonalSpace, "import:chatgpt-custom-instructions")...)
		}
	}
	if strings.EqualFold(msg.Content.ContentType, "user_editable_context") {
		add(msg.Content.UserProfile)
		add(msg.Content.UserInstructions)
	}
	if ctxData := msg.Metadata.UserContextMessageData; ctxData != nil {
		add(ctxData.AboutUserMessage)
		add(ctxData.AboutModelMessage)
	}
	return out
}

func extractChatGPTConversationNotes(conv chatGPTConversation) []CandidateNote {
	branch := reconstructActiveChatGPTBranch(conv)
	if len(branch) == 0 {
		return nil
	}
	var notes []CandidateNote
	var userTurns strings.Builder
	for _, msg := range branch {
		notes = append(notes, extractChatGPTCustomInstructions(msg)...)
		role := strings.ToLower(strings.TrimSpace(msg.Author.Role))
		name := strings.ToLower(strings.TrimSpace(msg.Author.Name))
		recip := strings.ToLower(strings.TrimSpace(msg.Recipient))
		txt := decodeContentPartsText(msg.Content)
		if txt == "" {
			continue
		}
		// ChatGPT Memory ("bio") tool saves explicit durable user facts!
		if recip == "bio" || (role == "tool" && name == "bio") {
			notes = append(notes, ParsePlainTextNotesWithSource(txt, memory.PersonalSpace, "import:chatgpt-bio")...)
			continue
		}
		if role == "user" && !strings.EqualFold(msg.Content.ContentType, "user_editable_context") {
			userTurns.WriteString(txt)
			userTurns.WriteByte('\n')
		}
	}
	for _, d := range extract.ExtractDirectives(userTurns.String(), memory.PersonalSpace) {
		if c, ok := NormalizeCandidate(CandidateNote{
			Space:     d.Space,
			Text:      d.Text,
			Class:     d.Class,
			Level:     d.Level,
			Locked:    d.Locked,
			HasSecret: d.HasSecret,
			Source:    "import:chatgpt-directive",
		}); ok {
			notes = append(notes, c)
		}
	}
	return notes
}

func streamChatGPTConversationArray(r io.Reader) ([]CandidateNote, error) {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('[') {
		return nil, errors.New("importer: expected JSON array in ChatGPT conversations shard")
	}
	var out []CandidateNote
	for dec.More() {
		var conv chatGPTConversation
		if err := dec.Decode(&conv); err != nil {
			return out, err
		}
		out = append(out, extractChatGPTConversationNotes(conv)...)
	}
	return out, nil
}

// ParseChatGPTZIP streams `conversations.json` and sharded `conversations-NNN.json` files in O(1) memory,
// reconstructing only the active `current_node` parent-pointer branch and extracting Custom Instructions,
// `bio` memory tool saves, and deterministic human directives.
func ParseChatGPTZIP(zr *zip.Reader) ([]CandidateNote, []string, error) {
	if zr == nil {
		return nil, nil, errors.New("importer: nil zip reader")
	}
	var notes []CandidateNote
	var sources []string
	for _, zf := range zr.File {
		base, ok := safeZIPBaseName(zf.Name)
		if !ok {
			return nil, nil, fmt.Errorf("importer: unsafe zip path %q rejected", zf.Name)
		}
		lower := strings.ToLower(base)
		isConvShard := lower == "conversations.json" ||
			(strings.HasPrefix(lower, "conversations-") && strings.HasSuffix(lower, ".json"))
		if !isConvShard {
			continue
		}
		rc, err := openBoundedZIPMember(zf)
		if err != nil {
			return nil, nil, err
		}
		shardNotes, sErr := streamChatGPTConversationArray(rc)
		_ = rc.Close()
		if sErr != nil {
			return nil, nil, fmt.Errorf("importer: %s: %w", base, sErr)
		}
		notes = append(notes, shardNotes...)
		sources = append(sources, base)
	}
	return notes, sources, nil
}
