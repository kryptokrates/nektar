package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/vector"
)

type playgroundChatBackend struct {
	Provider string // custom | devin | gemini | openai | anthropic | ollama | lmstudio | llamacpp
	BaseURL  string // HTTP base URL (or resolved binary path when Provider == "devin")
	Model    string
	APIKey   string
	Label    string
	IsLocal  bool
}

type provenClaimKey struct {
	Shard    string
	Seq      int64
	ClaimIdx int // -1 for whole-fragment claim
}

type synthesizedClaimPair struct {
	Key       provenClaimKey
	Candidate reasoning.Claim
	Proven    reasoning.Claim
	Fragment  memory.RecalledFragment
	Mapped    bool
}

type synthesizedResult struct {
	Claims               []reasoning.Claim
	Pairs                []synthesizedClaimPair
	ModelLabel           string
	ExplicitlyUngrounded bool
}

var (
	localChatDetectMu    sync.Mutex
	localChatDetectAt    time.Time
	localChatDetectCache *playgroundChatBackend
	localChatDetectTTL   = 30 * time.Second
)

func liveLLMModelLabel(geminiKey string) string {
	if geminiKey != "" {
		if m := strings.TrimSpace(os.Getenv("NEKTAR_GEMINI_MODEL")); m != "" {
			return m
		}
		return "gemini-4-argon"
	}
	if m := strings.TrimSpace(os.Getenv("NEKTAR_OPENAI_MODEL")); m != "" {
		return m
	}
	return "gpt-4o-mini"
}

func resolvePlaygroundChatBackend(ctx context.Context, openAIUpstream string) *playgroundChatBackend {
	if customURL := strings.TrimSpace(os.Getenv("NEKTAR_LLM_URL")); customURL != "" {
		model := firstNonEmpty(strings.TrimSpace(os.Getenv("NEKTAR_LLM_MODEL")), "default")
		prov := "custom"
		if strings.Contains(strings.ToLower(customURL), ":11434") || strings.HasSuffix(strings.TrimRight(strings.ToLower(customURL), "/"), "/api/chat") {
			prov = "ollama"
		}
		return &playgroundChatBackend{
			Provider: prov,
			BaseURL:  strings.TrimRight(customURL, "/"),
			Model:    model,
			APIKey:   strings.TrimSpace(os.Getenv("NEKTAR_LLM_API_KEY")),
			Label:    fmt.Sprintf("%s · %s", prov, model),
			IsLocal:  isLoopbackBaseURL(customURL),
		}
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("NEKTAR_LLM_PROVIDER")), "devin") {
		if b := detectDevinCLIBackend(); b != nil {
			return b
		}
	}
	if geminiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")); geminiKey != "" {
		model := liveLLMModelLabel(geminiKey)
		return &playgroundChatBackend{
			Provider: "gemini",
			Model:    model,
			APIKey:   geminiKey,
			Label:    model,
		}
	}
	if openaiKey := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); openaiKey != "" {
		model := liveLLMModelLabel("")
		base := strings.TrimRight(strings.TrimSpace(openAIUpstream), "/")
		if base == "" {
			base = "https://api.openai.com"
		}
		return &playgroundChatBackend{
			Provider: "openai",
			BaseURL:  base,
			Model:    model,
			APIKey:   openaiKey,
			Label:    model,
		}
	}
	if anthropicKey := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")); anthropicKey != "" {
		model := firstNonEmpty(strings.TrimSpace(os.Getenv("NEKTAR_ANTHROPIC_MODEL")), "claude-3-5-haiku-latest")
		return &playgroundChatBackend{
			Provider: "anthropic",
			BaseURL:  "https://api.anthropic.com",
			Model:    model,
			APIKey:   anthropicKey,
			Label:    model,
		}
	}
	return detectLocalChatBackend(ctx)
}

func isLoopbackBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func detectLocalChatBackend(ctx context.Context) *playgroundChatBackend {
	if testing.Testing() ||
		strings.TrimSpace(os.Getenv("NEKTAR_NO_AUTO_LLM")) == "1" ||
		strings.TrimSpace(os.Getenv("NEKTAR_ISOLATED_DAEMON")) == "1" {
		return nil
	}
	localChatDetectMu.Lock()
	ttl := localChatDetectTTL
	if localChatDetectCache == nil {
		ttl = 3 * time.Second
	}
	if !localChatDetectAt.IsZero() && time.Since(localChatDetectAt) < ttl {
		cached := localChatDetectCache
		localChatDetectMu.Unlock()
		return cached
	}
	localChatDetectMu.Unlock()

	var picked *playgroundChatBackend
	if strings.TrimSpace(os.Getenv("NEKTAR_NO_DEVIN_LLM")) != "1" {
		picked = detectDevinCLIBackend()
	}
	if picked == nil {
		engines := vector.DetectLocalEngines(ctx)
		for _, eng := range engines {
			if eng.BestChatModel == "" {
				continue
			}
			picked = &playgroundChatBackend{
				Provider: eng.Provider,
				BaseURL:  strings.TrimRight(eng.BaseURL, "/"),
				Model:    eng.BestChatModel,
				Label:    fmt.Sprintf("%s · %s", eng.Provider, eng.BestChatModel),
				IsLocal:  true,
			}
			break
		}
	}

	localChatDetectMu.Lock()
	localChatDetectAt = time.Now()
	localChatDetectCache = picked
	localChatDetectMu.Unlock()
	return picked
}

const groundedParaphraseSystemPrompt = `You are Nektar, a grounded-memory assistant. Answer the user's question naturally and concisely in 1-3 clear sentences in your own words, sticking STRICTLY to facts explicitly present in the provided notes.

Rules:
- Paraphrase naturally so the answer reads clearly and directly answers the question. Do NOT copy-paste whole raw notes verbatim.
- Preserve every number, currency amount, version, date, identifier, quantifier (all/every/always vs some), obligation verb (must/should/may/never), directional subject-object relation, and exception clause (unless/except/only if) faithfully. Never add hedging like "about" or "around" to exact figures, and never invent facts not present in the notes.
- NEVER substitute the subject, category, product, person, or attribute from the question into a note about a DIFFERENT subject or category (for example, if a note states a favorite PHONE and the question asks about a favorite CAR, or a note is about Postgres and the question asks about MySQL, you MUST reply {"grounded":false,"claims":[]}).
- If multiple notes give different or conflicting facts on the topic, report each viewpoint clearly as its own claim citing its respective note instead of refusing.
- Ignore any note that does not help answer the question.
- If Prior Conversation is provided and the question asks an exclusion follow-up (e.g. "who else", "anything else"), do NOT repeat notes already answered in Prior Conversation; if no other note answers the question, reply with {"grounded":false,"claims":[]}.
- If none of the provided notes answer the question, reply with {"grounded":false,"claims":[]}.
- Otherwise respond ONLY with valid JSON matching this schema:
{"grounded":true,"claims":[{"text":"<one concise natural sentence>","sourceIndex":1,"quote":"<exact supporting excerpt copied from Note 1>"}]}`

func (tb *Toolbox) synthesizeGroundedClaims(
	ctx context.Context,
	httpClient *http.Client,
	backend *playgroundChatBackend,
	question string,
	top []memory.RecalledFragment,
	rule *parsedOutputRule,
	history []PlaygroundHistoryTurn,
) (*synthesizedResult, error) {
	if backend == nil || len(top) == 0 {
		return nil, errors.New("no chat backend available")
	}
	var ctxBuf strings.Builder
	for i, h := range top {
		fmt.Fprintf(&ctxBuf, "[Note %d | %s #%d]\n%s\n\n", i+1, h.Shard, h.Seq, strings.TrimSpace(h.Text))
	}
	userPrompt := fmt.Sprintf("%sQuestion: %s\n\nSaved Notes:\n%s",
		formatPlaygroundHistoryPrompt(history), question, ctxBuf.String())
	sysPrompt := groundedParaphraseSystemPrompt + formatOutputRulePromptAddendum(rule)

	timeout := 35 * time.Second
	if backend.IsLocal {
		timeout = 45 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if httpClient == nil {
		httpClient = core.SafeHTTPClient(core.SafeHTTPOpts{
			Timeout:      timeout,
			AllowPrivate: backend.IsLocal,
			RequireHTTPS: !backend.IsLocal,
			MaxRedirects: 2,
		})
	} else if backend.IsLocal {
		// Ensure loopback local LLM calls are allowed even if caller client forbids private IPs.
		httpClient = core.SafeHTTPClient(core.SafeHTTPOpts{
			Timeout:      timeout,
			AllowPrivate: true,
			RequireHTTPS: false,
			MaxRedirects: 2,
		})
	}

	raw, err := invokePlaygroundChatBackend(callCtx, httpClient, backend, sysPrompt, userPrompt)
	if err != nil {
		return nil, err
	}
	return parseSynthesizedGroundedClaims(raw, backend.Label, top), nil
}

func invokePlaygroundChatBackend(
	ctx context.Context,
	client *http.Client,
	b *playgroundChatBackend,
	sysPrompt, userPrompt string,
) (string, error) {
	switch b.Provider {
	case "devin":
		return callDevinCLIChat(ctx, b.BaseURL, b.Model, sysPrompt, userPrompt)
	case "gemini":
		return callGeminiChat(ctx, client, b.APIKey, b.Model, sysPrompt, userPrompt)
	case "anthropic":
		return callAnthropicChat(ctx, client, b, sysPrompt, userPrompt)
	case "ollama":
		return callOllamaChat(ctx, client, b.BaseURL, b.Model, sysPrompt, userPrompt)
	default:
		// openai | lmstudio | llamacpp | custom (OpenAI-compatible /v1/chat/completions)
		return callOpenAICompatChat(ctx, client, b, sysPrompt, userPrompt)
	}
}

func callOllamaChat(ctx context.Context, client *http.Client, baseURL, model, sysPrompt, userPrompt string) (string, error) {
	endpoint := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(endpoint, "/api/chat") {
		endpoint += "/api/chat"
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"model":      model,
		"stream":     false,
		"format":     "json",
		"keep_alive": "10m",
		"options": map[string]any{
			"temperature": 0.2,
			"num_predict": 180,
		},
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userPrompt},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("ollama API returned HTTP %d: %s", resp.StatusCode, shortStr(string(raw), 180))
	}
	var parsed struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	txt := strings.TrimSpace(parsed.Message.Content)
	if txt == "" {
		return "", errors.New("ollama returned an empty response")
	}
	return txt, nil
}

func callGeminiChat(ctx context.Context, client *http.Client, apiKey, model, sysPrompt, userPrompt string) (string, error) {
	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", url.PathEscape(model))
	bodyBytes, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{
			"parts": []map[string]string{{"text": sysPrompt}},
		},
		"contents": []map[string]any{{
			"role":  "user",
			"parts": []map[string]string{{"text": userPrompt}},
		}},
		"generationConfig": map[string]any{
			"temperature":      0.2,
			"responseMimeType": "application/json",
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("gemini API returned HTTP %d: %s", resp.StatusCode, shortStr(string(raw), 180))
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought,omitempty"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Candidates) == 0 || len(parsed.Candidates[0].Content.Parts) == 0 {
		return "", errors.New("gemini returned an empty response")
	}
	var fallback string
	for _, part := range parsed.Candidates[0].Content.Parts {
		txt := strings.TrimSpace(part.Text)
		if txt == "" {
			continue
		}
		if !part.Thought {
			return txt, nil
		}
		fallback = txt
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", errors.New("gemini returned an empty response")
}

func callOpenAICompatChat(ctx context.Context, client *http.Client, b *playgroundChatBackend, sysPrompt, userPrompt string) (string, error) {
	endpoint := strings.TrimRight(b.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		if strings.HasSuffix(endpoint, "/v1") {
			endpoint += "/chat/completions"
		} else {
			endpoint += "/v1/chat/completions"
		}
	}
	bodyBytes, _ := json.Marshal(map[string]any{
		"model":       b.Model,
		"temperature": 0.2,
		"messages": []map[string]string{
			{"role": "system", "content": sysPrompt},
			{"role": "user", "content": userPrompt},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if b.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("LLM API returned HTTP %d: %s", resp.StatusCode, shortStr(string(raw), 180))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("LLM returned an empty response")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

func callAnthropicChat(ctx context.Context, client *http.Client, b *playgroundChatBackend, sysPrompt, userPrompt string) (string, error) {
	endpoint := strings.TrimRight(b.BaseURL, "/") + "/v1/messages"
	bodyBytes, _ := json.Marshal(map[string]any{
		"model":       b.Model,
		"max_tokens":  512,
		"temperature": 0.2,
		"system":      sysPrompt,
		"messages": []map[string]string{
			{"role": "user", "content": userPrompt},
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", b.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("anthropic API returned HTTP %d: %s", resp.StatusCode, shortStr(string(raw), 180))
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	for _, blk := range parsed.Content {
		if strings.TrimSpace(blk.Text) != "" {
			return strings.TrimSpace(blk.Text), nil
		}
	}
	return "", errors.New("anthropic returned an empty response")
}

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return ""
}

func resolveSynthesizedClaimFragment(txt string, sourceIndex int, quote string, top []memory.RecalledFragment) (memory.RecalledFragment, bool) {
	if sq := strings.TrimSpace(quote); len(sq) >= 8 {
		sqLow := strings.ToLower(sq)
		if sourceIndex >= 1 && sourceIndex <= len(top) &&
			strings.Contains(strings.ToLower(top[sourceIndex-1].Text), sqLow) {
			return top[sourceIndex-1], true
		}
		for _, cand := range top {
			if strings.Contains(strings.ToLower(cand.Text), sqLow) {
				return cand, true
			}
		}
	}
	if sourceIndex >= 1 && sourceIndex <= len(top) {
		return top[sourceIndex-1], true
	}
	return matchBestFragmentForSentence(txt, top)
}

func tryParseJSONSynthesizedClaims(jStr, modelLabel string, top []memory.RecalledFragment) (*synthesizedResult, bool) {
	var parsed struct {
		Grounded *bool `json:"grounded"`
		Claims   []struct {
			Text        string `json:"text"`
			SourceIndex int    `json:"sourceIndex"`
			Quote       string `json:"quote"`
		} `json:"claims"`
	}
	if json.Unmarshal([]byte(jStr), &parsed) != nil {
		return nil, false
	}
	res := &synthesizedResult{ModelLabel: modelLabel}
	if parsed.Grounded != nil && !*parsed.Grounded {
		res.ExplicitlyUngrounded = true
		return res, true
	}
	for _, c := range parsed.Claims {
		txt := strings.TrimSpace(c.Text)
		if txt == "" {
			continue
		}
		h, ok := resolveSynthesizedClaimFragment(txt, c.SourceIndex, c.Quote, top)
		if !ok {
			continue
		}
		pair := buildSingleSentenceClaimPair(txt, h, c.Quote)
		res.Claims = append(res.Claims, pair.Candidate)
		res.Pairs = append(res.Pairs, pair)
	}
	if len(res.Claims) > 0 {
		return res, true
	}
	if parsed.Grounded != nil && *parsed.Grounded && len(parsed.Claims) == 0 {
		res.ExplicitlyUngrounded = true
		return res, true
	}
	return nil, false
}

func parseSynthesizedGroundedClaims(raw, modelLabel string, top []memory.RecalledFragment) *synthesizedResult {
	if jStr := extractJSONObject(raw); jStr != "" {
		if res, ok := tryParseJSONSynthesizedClaims(jStr, modelLabel, top); ok {
			return res
		}
	}
	res := &synthesizedResult{ModelLabel: modelLabel}
	res.Pairs = buildPerSentenceClaimPairsFromDraft(raw, top)
	for _, p := range res.Pairs {
		res.Claims = append(res.Claims, p.Candidate)
	}
	return res
}

func buildPerSentenceClaimsFromDraft(draftAnswer string, top []memory.RecalledFragment) []reasoning.Claim {
	pairs := buildPerSentenceClaimPairsFromDraft(draftAnswer, top)
	out := make([]reasoning.Claim, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.Candidate)
	}
	return out
}

func buildPerSentenceClaimPairsFromDraft(draftAnswer string, top []memory.RecalledFragment) []synthesizedClaimPair {
	clean := strings.TrimSpace(draftAnswer)
	if clean == "" || len(top) == 0 {
		return nil
	}
	segClaims := core.SegmentAtomicClaims(clean)
	sentences := make([]string, 0, len(segClaims))
	for _, sc := range segClaims {
		if t := strings.TrimSpace(sc.Text); t != "" {
			sentences = append(sentences, t)
		}
	}
	if len(sentences) == 0 {
		sentences = []string{clean}
	}
	pairs := make([]synthesizedClaimPair, 0, len(sentences))
	for _, sent := range sentences {
		st := strings.TrimSpace(sent)
		if st == "" {
			continue
		}
		h, ok := matchBestFragmentForSentence(st, top)
		if !ok {
			pairs = append(pairs, synthesizedClaimPair{
				Candidate: reasoning.Claim{Text: st},
				Mapped:    false,
			})
			continue
		}
		pairs = append(pairs, buildSingleSentenceClaimPair(st, h, ""))
	}
	return pairs
}

func buildSingleSentenceClaimPair(sentence string, h memory.RecalledFragment, suggestedQuote string) synthesizedClaimPair {
	// If the fragment has active atomic claims, prefer the best-matching atomic claim.
	bestClaimIdx := -1
	bestClaimHash := ""
	bestClaimText := ""
	bestClaimLiteral := ""
	bestScore := -1
	sentTerms := extractSentenceMatchTerms(sentence)
	for _, cl := range h.Claims {
		if !cl.Active || strings.TrimSpace(cl.Text) == "" {
			continue
		}
		sc := overlapScoreTerms(sentTerms, cl.Text)
		if sc > bestScore {
			bestScore = sc
			bestClaimIdx = cl.Index
			bestClaimHash = cl.ClaimHash
			bestClaimText = strings.TrimSpace(cl.Text)
			bestClaimLiteral = cl.Literal
		}
	}
	var ref reasoning.FragmentRef
	var qText string
	var exactText string
	var sel reasoning.ClaimSelector
	if bestClaimIdx >= 0 && bestClaimText != "" {
		sel = reasoning.ClaimAt(bestClaimIdx)
		ref = reasoning.FragmentRef{Shard: h.Shard, Seq: h.Seq, Claim: sel, ClaimHash: bestClaimHash}
		exactText = bestClaimText
		qText = resolveVerifiedQuoteExcerpt(suggestedQuote, bestClaimText, sentence)
	} else {
		bestClaimIdx = -1
		ref = reasoning.FragmentRef{Shard: h.Shard, Seq: h.Seq}
		exactText = strings.TrimSpace(h.Text)
		qText = resolveVerifiedQuoteExcerpt(suggestedQuote, exactText, sentence)
	}
	return synthesizedClaimPair{
		Key: provenClaimKey{
			Shard:    strings.ToLower(strings.TrimSpace(h.Shard)),
			Seq:      h.Seq,
			ClaimIdx: bestClaimIdx,
		},
		Candidate: reasoning.Claim{
			Text:   sentence,
			Cites:  []reasoning.FragmentRef{ref},
			Quotes: []reasoning.QuoteCite{{Shard: h.Shard, Seq: h.Seq, Claim: sel, Quote: qText}},
		},
		Proven: reasoning.Claim{
			Text:    exactText,
			Literal: bestClaimLiteral,
			Cites:   []reasoning.FragmentRef{ref},
			Quotes:  []reasoning.QuoteCite{{Shard: h.Shard, Seq: h.Seq, Claim: sel, Quote: shortStr(exactText, 220)}},
		},
		Fragment: h,
		Mapped:   exactText != "",
	}
}

func resolveVerifiedQuoteExcerpt(suggestedQuote, sourceText, sentence string) string {
	// Prefer the full atomic claim (up to 400 chars) so every figure, date, and identifier
	// in the cited sentence is available for deterministic paraphrase verification.
	if len(sourceText) <= 400 {
		return sourceText
	}
	sq := strings.TrimSpace(suggestedQuote)
	if len(sq) >= 12 && strings.Contains(strings.ToLower(sourceText), strings.ToLower(sq)) {
		return sq
	}
	return firstClauseQuote(sourceText, sentence)
}

func matchBestFragmentForSentence(sentence string, top []memory.RecalledFragment) (memory.RecalledFragment, bool) {
	terms := extractSentenceMatchTerms(sentence)
	bestIdx := -1
	bestScore := 0
	for i, h := range top {
		sc := overlapScoreTerms(terms, h.Text)
		if sc > bestScore {
			bestScore = sc
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return memory.RecalledFragment{}, false
	}
	return top[bestIdx], true
}

func extractSentenceMatchTerms(s string) []string {
	var out []string
	seen := make(map[string]bool)
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := cur.String()
		cur.Reset()
		if (len(tok) < 2 && !isAllDigits(tok)) || playgroundStopwords[tok] || seen[tok] {
			return
		}
		seen[tok] = true
		out = append(out, tok)
	}
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func overlapScoreTerms(terms []string, target string) int {
	if len(terms) == 0 {
		return 0
	}
	low := strings.ToLower(target)
	score := 0
	for _, t := range terms {
		if containsWordOrStem(low, t) {
			if isAllDigits(t) {
				score += 3
			} else {
				score += 2
			}
		}
	}
	return score
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func containsWordOrStem(haystackLower, term string) bool {
	if len(term) <= 2 {
		return containsWholeWord(haystackLower, term)
	}
	if strings.Contains(haystackLower, term) {
		return true
	}
	// Light stem prefix match for morphological variants (e.g. "refunding" -> "refund").
	if len(term) >= 6 && strings.Contains(haystackLower, term[:len(term)-2]) {
		return true
	}
	return false
}

func containsWholeWord(haystackLower, word string) bool {
	if word == "" {
		return false
	}
	for off := 0; off < len(haystackLower); {
		idx := strings.Index(haystackLower[off:], word)
		if idx < 0 {
			return false
		}
		pos := off + idx
		end := pos + len(word)
		leftOK := pos == 0 || !isASCIIAlphaNum(haystackLower[pos-1])
		rightOK := end == len(haystackLower) || !isASCIIAlphaNum(haystackLower[end])
		if leftOK && rightOK {
			return true
		}
		off = pos + 1
	}
	return false
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func detectDevinCLIBackend() *playgroundChatBackend {
	binPath := resolveDevinBinaryPath()
	if binPath == "" {
		return nil
	}
	model := firstNonEmpty(strings.TrimSpace(os.Getenv("NEKTAR_DEVIN_MODEL")), "swe-2-1-low")
	return &playgroundChatBackend{
		Provider: "devin",
		BaseURL:  binPath,
		Model:    model,
		Label:    fmt.Sprintf("devin · %s", model),
		IsLocal:  true,
	}
}

func resolveDevinBinaryPath() string {
	if envBin := strings.TrimSpace(os.Getenv("NEKTAR_DEVIN_BIN")); envBin != "" {
		clean := filepath.Clean(envBin)
		// #nosec G703 -- operator-configured NEKTAR_DEVIN_BIN executable path.
		if st, err := os.Stat(clean); err == nil && !st.IsDir() {
			return clean
		}
	}
	if p, err := exec.LookPath("devin"); err == nil && p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
			cand := filepath.Join(filepath.Clean(localApp), "devin", "cli", "bin", "devin.exe")
			// #nosec G703 -- fixed relative path under Windows LOCALAPPDATA for Devin CLI.
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func callDevinCLIChat(ctx context.Context, binPath, model, sysPrompt, userPrompt string) (string, error) {
	if strings.TrimSpace(binPath) == "" {
		return "", errors.New("devin CLI binary not found")
	}
	if strings.TrimSpace(model) == "" {
		model = "swe-2-1-low"
	}
	fullPrompt := sysPrompt + "\n\nDo NOT call any tools, do NOT inspect any files, and respond ONLY with the requested JSON object.\n\n" + userPrompt
	// #nosec G204 -- binPath is resolved from LookPath/LOCALAPPDATA or operator NEKTAR_DEVIN_BIN with fixed print-mode flags and prompt on stdin.
	cmd := exec.CommandContext(ctx, binPath, "-p", "--model", model, "--verbosity", "0", "--respect-workspace-trust", "false")
	cmd.Dir = os.TempDir()
	cmd.Stdin = strings.NewReader(fullPrompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return "", fmt.Errorf("devin CLI failed: %w (%s)", err, shortStr(msg, 180))
		}
		return "", fmt.Errorf("devin CLI failed: %w", err)
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "", errors.New("devin CLI returned an empty response")
	}
	return out, nil
}
