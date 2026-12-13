package importer

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func safeZIPBaseName(entryName string) (string, bool) {
	clean := path.Clean(strings.ReplaceAll(strings.TrimSpace(entryName), "\\", "/"))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", false
	}
	return path.Base(clean), true
}

func openBoundedZIPMember(zf *zip.File) (io.ReadCloser, error) {
	if zf.UncompressedSize64 > uint64(MaxZIPMemberBytes) {
		return nil, fmt.Errorf("importer: zip member %q exceeds 64 MiB safety cap", zf.Name)
	}
	rc, err := zf.Open()
	if err != nil {
		return nil, err
	}
	return &boundedReadCloser{r: io.LimitReader(rc, MaxZIPMemberBytes), c: rc}, nil
}

type boundedReadCloser struct {
	r io.Reader
	c io.Closer
}

func (b *boundedReadCloser) Read(p []byte) (int, error) { return b.r.Read(p) }
func (b *boundedReadCloser) Close() error               { return b.c.Close() }

// SniffZIPFormat inspects a ZIP archive's central directory in < 1 ms without decompressing payloads.
func SniffZIPFormat(zr *zip.Reader) (Format, error) {
	if zr == nil {
		return "", errors.New("importer: nil zip reader")
	}
	hasNektarMarker := false
	hasClaudeMarker := false
	hasConversations := false
	for _, zf := range zr.File {
		base, ok := safeZIPBaseName(zf.Name)
		if !ok {
			return "", fmt.Errorf("importer: unsafe zip path %q rejected", zf.Name)
		}
		norm := path.Clean(strings.ReplaceAll(strings.TrimSpace(zf.Name), "\\", "/"))
		lower := strings.ToLower(base)
		switch {
		case norm == verifycore.ArchiveManifestPath || norm == verifycore.ArchiveVaultEnvelopePath:
			hasNektarMarker = true
		case lower == "memories.json" || lower == "projects.json":
			hasClaudeMarker = true
		case lower == "conversations.json" || (strings.HasPrefix(lower, "conversations-") && strings.HasSuffix(lower, ".json")):
			hasConversations = true
		}
	}
	if hasNektarMarker {
		return FormatNektarZIP, nil
	}
	if hasClaudeMarker {
		return FormatClaudeZIP, nil
	}
	if hasConversations {
		return FormatChatGPTZIP, nil
	}
	return "", errors.New("importer: unrecognized ZIP export (expected a Nektar Space .zip, Claude memories.json/projects.json, or ChatGPT conversations*.json)")
}

type claudeMemoryRecord struct {
	ConversationsMemory string `json:"conversations_memory"`
	Content             string `json:"content"`
	Text                string `json:"text"`
}

type claudeProjectDoc struct {
	FileName string `json:"file_name"`
	Content  string `json:"content"`
}

type claudeProjectRecord struct {
	Name           string             `json:"name"`
	Description    string             `json:"description"`
	PromptTemplate string             `json:"prompt_template"`
	Docs           []claudeProjectDoc `json:"docs"`
}

type claudeConversationRecord struct {
	Name         string `json:"name"`
	ChatMessages []struct {
		Sender string `json:"sender"`
		Text   string `json:"text"`
	} `json:"chat_messages"`
}

func parseClaudeMemoriesJSON(r io.Reader) []CandidateNote {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil
	}
	var out []CandidateNote
	var arr []claudeMemoryRecord
	if json.Unmarshal(raw, &arr) == nil && len(arr) > 0 {
		for _, m := range arr {
			for _, blob := range []string{m.ConversationsMemory, m.Content, m.Text} {
				if strings.TrimSpace(blob) != "" {
					out = append(out, ParsePlainTextNotesWithSource(blob, memory.PersonalSpace, "import:claude-memories")...)
				}
			}
		}
		return out
	}
	var single claudeMemoryRecord
	if json.Unmarshal(raw, &single) == nil {
		for _, blob := range []string{single.ConversationsMemory, single.Content, single.Text} {
			if strings.TrimSpace(blob) != "" {
				out = append(out, ParsePlainTextNotesWithSource(blob, memory.PersonalSpace, "import:claude-memories")...)
			}
		}
	}
	return out
}

func parseClaudeProjectsJSON(r io.Reader) []CandidateNote {
	var projs []claudeProjectRecord
	if json.NewDecoder(r).Decode(&projs) != nil {
		return nil
	}
	var out []CandidateNote
	for _, p := range projs {
		slug := memory.ProjectSlug(p.Name)
		space := memory.PersonalSpace
		if slug != "" {
			space = memory.ProjectSpacePrefix + slug
		}
		if pt := strings.TrimSpace(p.PromptTemplate); pt != "" {
			out = append(out, ParseMarkdownRuleFile("prompt_template.md", pt, space, "import:claude-project", false)...)
		} else if desc := strings.TrimSpace(p.Description); desc != "" {
			if c, ok := NormalizeCandidate(CandidateNote{
				Space:  space,
				Text:   desc,
				Class:  "architecture",
				Source: "import:claude-project",
			}); ok {
				out = append(out, c)
			}
		}
		for _, doc := range p.Docs {
			if strings.TrimSpace(doc.Content) == "" {
				continue
			}
			out = append(out, ParseMarkdownRuleFile(doc.FileName, doc.Content, space, "import:claude-project-doc", false)...)
		}
	}
	return out
}

func streamClaudeConversationsJSON(r io.Reader) []CandidateNote {
	dec := json.NewDecoder(r)
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return nil
	}
	var out []CandidateNote
	for dec.More() {
		var conv claudeConversationRecord
		if dec.Decode(&conv) != nil {
			break
		}
		var sb strings.Builder
		for _, msg := range conv.ChatMessages {
			if strings.EqualFold(msg.Sender, "human") || strings.EqualFold(msg.Sender, "user") {
				sb.WriteString(msg.Text)
				sb.WriteByte('\n')
			}
		}
		for _, d := range extract.ExtractDirectives(sb.String(), memory.PersonalSpace) {
			if c, ok := NormalizeCandidate(CandidateNote{
				Space:     d.Space,
				Text:      d.Text,
				Class:     d.Class,
				Level:     d.Level,
				Locked:    d.Locked,
				HasSecret: d.HasSecret,
				Source:    "import:claude-chat",
			}); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

// ParseClaudeZIP selectively extracts `memories.json` and `projects.json` in < 200 ms,
// skipping multi-hundred-MB `conversations.json` unless includeChats == true.
func ParseClaudeZIP(zr *zip.Reader, includeChats bool) ([]CandidateNote, []string, error) {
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
		if lower == "conversations.json" && !includeChats {
			continue
		}
		if lower != "memories.json" && lower != "projects.json" && lower != "conversations.json" {
			continue
		}
		rc, err := openBoundedZIPMember(zf)
		if err != nil {
			return nil, nil, err
		}
		switch lower {
		case "memories.json":
			notes = append(notes, parseClaudeMemoriesJSON(rc)...)
			sources = append(sources, base)
		case "projects.json":
			notes = append(notes, parseClaudeProjectsJSON(rc)...)
			sources = append(sources, base)
		case "conversations.json":
			notes = append(notes, streamClaudeConversationsJSON(rc)...)
			sources = append(sources, base)
		}
		_ = rc.Close()
	}
	return notes, sources, nil
}
