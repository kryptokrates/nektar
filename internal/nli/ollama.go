package nli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultOllamaURL     = "http://127.0.0.1:11434"
	defaultOllamaTimeout = 4 * time.Second
	ollamaMaxRespBytes   = 64 << 10
)

// Preferred dedicated Ollama NLI / groundedness models in priority order.
var preferredOllamaNLIModels = []string{
	"bespoke-minicheck",
	"granite3-guardian",
	"granite-guardian",
	"ibm/granite-guardian",
}

// OllamaConfig configures a loopback Ollama NLI factuality verifier.
type OllamaConfig struct {
	BaseURL string
	Model   string
	Timeout time.Duration
}

// OllamaVerifier calls a local Ollama guardrail/factuality model (e.g. bespoke-minicheck
// or ibm/granite-guardian) on loopback to verify whether a premise strictly entails a claim.
type OllamaVerifier struct {
	baseURL    string
	model      string
	httpClient *http.Client

	mu          sync.Mutex
	consecFails int
	openUntil   time.Time
}

// NewOllamaVerifier creates a loopback-only Ollama NLI verifier.
func NewOllamaVerifier(cfg OllamaConfig) (*OllamaVerifier, error) {
	rawURL := strings.TrimSpace(cfg.BaseURL)
	if rawURL == "" {
		rawURL = defaultOllamaURL
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("nli/ollama: invalid baseURL %q", rawURL)
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil, fmt.Errorf("nli/ollama: refusing non-loopback host %q", host)
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = "bespoke-minicheck"
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultOllamaTimeout
	}
	return &OllamaVerifier{
		baseURL: strings.TrimRight(rawURL, "/"),
		model:   model,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}, nil
}

// TryDetectOllamaVerifier checks loopback Ollama /api/tags and returns a verifier ONLY if a
// dedicated fact-checking / guardrail model (bespoke-minicheck or granite-guardian) is installed.
func TryDetectOllamaVerifier(ctx context.Context, baseURL string) (*OllamaVerifier, error) {
	if strings.TrimSpace(baseURL) == "" {
		baseURL = defaultOllamaURL
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("nli/ollama: invalid URL %q", baseURL)
	}
	host := strings.ToLower(u.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil, fmt.Errorf("nli/ollama: non-loopback host %q", host)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 500 * time.Millisecond}).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nli/ollama: /api/tags HTTP %d", resp.StatusCode)
	}
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, ollamaMaxRespBytes)).Decode(&tags); err != nil {
		return nil, err
	}
	for _, pref := range preferredOllamaNLIModels {
		for _, m := range tags.Models {
			low := strings.ToLower(strings.TrimSpace(m.Name))
			if low == pref || strings.HasPrefix(low, pref+":") || strings.Contains(low, pref) {
				return NewOllamaVerifier(OllamaConfig{BaseURL: baseURL, Model: m.Name})
			}
		}
	}
	return nil, errors.New("nli/ollama: no dedicated NLI/guardrail model installed")
}

func (v *OllamaVerifier) ModelID() string  { return v.model }
func (v *OllamaVerifier) Provider() string { return "ollama" }
func (v *OllamaVerifier) Close() error     { return nil }

// VerifyEntailment queries the local Ollama fact-checking model with temperature=0 and parses
// its strict entailment/contradiction/neutral classification.
func (v *OllamaVerifier) VerifyEntailment(ctx context.Context, premise, hypothesis string) (Verdict, error) {
	p := strings.TrimSpace(premise)
	h := strings.TrimSpace(hypothesis)
	if p == "" || h == "" {
		return Verdict{}, ErrEmptyInput
	}
	v.mu.Lock()
	if time.Now().Before(v.openUntil) {
		v.mu.Unlock()
		return Verdict{}, ErrVerifierUnavailable
	}
	v.mu.Unlock()

	start := time.Now()
	body := map[string]any{
		"model":  v.model,
		"stream": false,
		"options": map[string]any{
			"temperature": 0,
			"num_predict": 8,
		},
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": "You are a strict Natural Language Inference verifier. Reply with ONLY one word: ENTAILMENT if the Claim is completely and literally supported by the Document with no entity/category substitution or unsupported additions, CONTRADICTION if it contradicts or swaps entities/categories, or NEUTRAL if unsupported.",
			},
			{
				"role":    "user",
				"content": fmt.Sprintf("Document: %s\n\nClaim: %s\n\nVerdict:", p, h),
			},
		},
	}
	rawBody, err := json.Marshal(body)
	if err != nil {
		return Verdict{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.baseURL+"/api/chat", bytes.NewReader(rawBody))
	if err != nil {
		return Verdict{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := v.httpClient.Do(req)
	if err != nil {
		v.recordFailure()
		return Verdict{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		v.recordFailure()
		return Verdict{}, fmt.Errorf("nli/ollama: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, ollamaMaxRespBytes)).Decode(&out); err != nil {
		v.recordFailure()
		return Verdict{}, err
	}
	v.recordSuccess()

	verdict := parseOllamaNLIReply(out.Message.Content)
	verdict.Model = v.model
	verdict.Provider = "ollama"
	verdict.LatencyMs = max(int64(1), time.Since(start).Milliseconds())
	return verdict, nil
}

func (v *OllamaVerifier) recordFailure() {
	v.mu.Lock()
	v.consecFails++
	if v.consecFails >= 3 {
		v.openUntil = time.Now().Add(30 * time.Second)
	}
	v.mu.Unlock()
}

func (v *OllamaVerifier) recordSuccess() {
	v.mu.Lock()
	v.consecFails = 0
	v.openUntil = time.Time{}
	v.mu.Unlock()
}

func parseOllamaNLIReply(raw string) Verdict {
	tok := strings.ToLower(strings.TrimSpace(raw))
	tok = strings.Trim(tok, ".,:;!\"'` \t\r\n")
	if fields := strings.Fields(tok); len(fields) > 0 {
		tok = fields[0]
	}
	switch {
	case tok == "yes" || strings.HasPrefix(tok, "entail") || tok == "supported":
		return Verdict{Entailment: 0.95, Neutral: 0.04, Contradiction: 0.01, Label: "entailment"}
	case tok == "no" || strings.HasPrefix(tok, "contradict") || tok == "unsupported":
		return Verdict{Entailment: 0.02, Neutral: 0.08, Contradiction: 0.90, Label: "contradiction"}
	default:
		return Verdict{Entailment: 0.05, Neutral: 0.90, Contradiction: 0.05, Label: "neutral"}
	}
}
