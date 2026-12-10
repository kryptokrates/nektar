package nli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
)

const (
	// DefaultMinEntailment is the conservative floor for accepting a paraphrased claim as
	// semantically entailed by its cited quote(s) under 3-class NLI softmax.
	DefaultMinEntailment = 0.55
	// DefaultMaxContradiction is the ceiling above which a claim is rejected as contradicting
	// its cited quote(s).
	DefaultMaxContradiction = 0.35

	// DefaultHugotModel is a compact, battle-tested 3-class NLI cross-encoder with pre-exported
	// quantized INT8 ONNX weights (~87 MB) trained on MNLI + FEVER + ANLI + WANLI.
	DefaultHugotModel    = "Xenova/nli-deberta-v3-xsmall"
	DefaultHugotOnnxPath = "onnx/model_quantized.onnx"

	defaultCacheSize = 512
	defaultCacheTTL  = 15 * time.Minute
)

var (
	ErrVerifierUnavailable = errors.New("nli: verifier not ready")
	ErrEmptyInput          = errors.New("nli: premise and hypothesis must be non-empty")
)

// Verdict represents a 3-class Natural Language Inference (NLI) judgment for (Premise ⊢ Hypothesis).
type Verdict struct {
	Entailment    float64 `json:"entailment"`
	Neutral       float64 `json:"neutral"`
	Contradiction float64 `json:"contradiction"`
	Label         string  `json:"label"` // "entailment" | "neutral" | "contradiction"
	Model         string  `json:"model"`
	Provider      string  `json:"provider"` // "hugot" | "ollama"
	LatencyMs     int64   `json:"latencyMs"`
	Cached        bool    `json:"cached,omitempty"`
}

// IsEntailed returns true iff the verdict clears the conservative entailment threshold and
// stays below the contradiction cap (fail-closed on neutral or contradictory claims).
func (v Verdict) IsEntailed(minEntailment, maxContradiction float64) bool {
	if minEntailment <= 0 {
		minEntailment = DefaultMinEntailment
	}
	if maxContradiction <= 0 {
		maxContradiction = DefaultMaxContradiction
	}
	return v.Entailment >= minEntailment && v.Contradiction <= maxContradiction
}

// Verifier scores whether premise strictly entails hypothesis.
type Verifier interface {
	VerifyEntailment(ctx context.Context, premise, hypothesis string) (Verdict, error)
	ModelID() string
	Provider() string
	Close() error
}

// Status summarizes live NLI verifier readiness for /v1/status diagnostics.
type Status struct {
	Enabled   bool   `json:"enabled"`
	Ready     bool   `json:"ready"`
	Loading   bool   `json:"loading,omitempty"`
	Provider  string `json:"provider"`
	Model     string `json:"model,omitempty"`
	CacheDir  string `json:"cacheDir,omitempty"`
	LastError string `json:"lastError,omitempty"`
}

// Config configures the NLI Manager.
type Config struct {
	Provider         string  // auto | hugot | ollama | off (default: auto -> hugot)
	Model            string  // HF repo for hugot or Ollama model name
	OnnxFilePath     string  // optional ONNX path inside HF repo (default: onnx/model_quantized.onnx)
	CacheDir         string  // model cache directory (default: ~/.nektar/models)
	OllamaURL        string  // default: http://127.0.0.1:11434
	Offline          bool    // if true, never download models over network; use cached only
	MinEntailment    float64 // default DefaultMinEntailment
	MaxContradiction float64 // default DefaultMaxContradiction
}

// ConfigFromEnv resolves Config from NEKTAR_NLI_* environment variables.
func ConfigFromEnv(baseDir string) Config {
	prov := strings.ToLower(strings.TrimSpace(os.Getenv("NEKTAR_NLI_PROVIDER")))
	if prov == "" {
		prov = "auto"
	}
	model := strings.TrimSpace(os.Getenv("NEKTAR_NLI_MODEL"))
	onnxPath := strings.TrimSpace(os.Getenv("NEKTAR_NLI_ONNX_PATH"))
	cacheDir := strings.TrimSpace(os.Getenv("NEKTAR_NLI_CACHE_DIR"))
	if cacheDir == "" {
		if strings.TrimSpace(baseDir) == "" {
			baseDir = core.NektarBaseDir()
		}
		cacheDir = filepath.Join(baseDir, "models")
	}
	ollamaURL := strings.TrimSpace(os.Getenv("NEKTAR_NLI_OLLAMA_URL"))
	if ollamaURL == "" {
		ollamaURL = "http://127.0.0.1:11434"
	}
	offline := os.Getenv("NEKTAR_OFFLINE") == "1" || os.Getenv("NEKTAR_NLI_OFFLINE") == "1"
	return Config{
		Provider:         prov,
		Model:            model,
		OnnxFilePath:     onnxPath,
		CacheDir:         cacheDir,
		OllamaURL:        ollamaURL,
		Offline:          offline,
		MinEntailment:    DefaultMinEntailment,
		MaxContradiction: DefaultMaxContradiction,
	}
}

type cachedVerdict struct {
	verdict   Verdict
	expiresAt time.Time
}

// Manager wraps an active Verifier with lazy/background initialization and an in-memory LRU cache.
// It implements reasoning.EntailmentChecker-compatible semantics and degrades cleanly when loading or disabled.
type Manager struct {
	cfg Config

	mu        sync.RWMutex
	backend   Verifier
	loading   bool
	closed    bool
	lastError string

	cacheMu sync.Mutex
	cache   map[string]cachedVerdict
}

// NewManager constructs an NLI Manager without blocking. Call StartBackground(ctx) to warm up
// the configured backend asynchronously, or AttachBackend(v) in tests.
func NewManager(cfg Config) *Manager {
	if cfg.Provider == "" {
		cfg.Provider = "auto"
	}
	if cfg.MinEntailment <= 0 {
		cfg.MinEntailment = DefaultMinEntailment
	}
	if cfg.MaxContradiction <= 0 {
		cfg.MaxContradiction = DefaultMaxContradiction
	}
	return &Manager{
		cfg:   cfg,
		cache: make(map[string]cachedVerdict),
	}
}

// AttachBackend injects a pre-built Verifier (useful for unit tests or custom providers).
func (m *Manager) AttachBackend(v Verifier) {
	m.mu.Lock()
	old := m.backend
	m.backend = v
	m.loading = false
	m.lastError = ""
	m.mu.Unlock()
	if old != nil && old != v {
		_ = old.Close()
	}
}

// StartBackground initializes the configured NLI backend asynchronously so server startup stays instant.
func (m *Manager) StartBackground(ctx context.Context) {
	prov := strings.ToLower(strings.TrimSpace(m.cfg.Provider))
	if prov == "off" || prov == "disabled" || prov == "none" {
		return
	}
	m.mu.Lock()
	if m.loading || m.backend != nil || m.closed {
		m.mu.Unlock()
		return
	}
	m.loading = true
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.loading = false
			m.mu.Unlock()
		}()
		v, err := m.initBackend(ctx, prov)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed {
			if v != nil {
				_ = v.Close()
			}
			return
		}
		if err != nil {
			m.lastError = err.Error()
			slog.Warn("nli verifier unavailable (Tier 1 prose/v3 guard remains active)", "provider", prov, "err", err)
			return
		}
		m.backend = v
		m.lastError = ""
		slog.Info("nli verifier ready", "provider", v.Provider(), "model", v.ModelID())
	}()
}

func (m *Manager) initBackend(ctx context.Context, prov string) (Verifier, error) {
	switch prov {
	case "ollama":
		return NewOllamaVerifier(OllamaConfig{
			BaseURL: m.cfg.OllamaURL,
			Model:   m.cfg.Model,
		})
	case "hugot", "auto":
		model := m.cfg.Model
		onnxPath := m.cfg.OnnxFilePath
		if model == "" {
			model = DefaultHugotModel
			if onnxPath == "" {
				onnxPath = DefaultHugotOnnxPath
			}
		}
		v, err := NewHugotVerifier(ctx, HugotConfig{
			ModelName:    model,
			OnnxFilePath: onnxPath,
			CacheDir:     m.cfg.CacheDir,
			Offline:      m.cfg.Offline,
		})
		if err == nil {
			return v, nil
		}
		// In auto mode, fall back to a dedicated local Ollama guardrail model if installed.
		if prov == "auto" {
			if ov, oErr := TryDetectOllamaVerifier(ctx, m.cfg.OllamaURL); oErr == nil && ov != nil {
				return ov, nil
			}
		}
		return nil, err
	default:
		return nil, fmt.Errorf("nli: unknown provider %q", prov)
	}
}

// Status reports live NLI verifier state.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{Provider: "off"}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	prov := m.cfg.Provider
	enabled := prov != "off" && prov != "disabled" && prov != "none"
	st := Status{
		Enabled:   enabled,
		Ready:     m.backend != nil,
		Loading:   m.loading,
		Provider:  prov,
		CacheDir:  m.cfg.CacheDir,
		LastError: m.lastError,
	}
	if m.backend != nil {
		st.Provider = m.backend.Provider()
		st.Model = m.backend.ModelID()
	}
	return st
}

// Ready reports whether a neural NLI backend is loaded and available.
func (m *Manager) Ready() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	ok := m.backend != nil && !m.closed
	m.mu.RUnlock()
	return ok
}

// VerifyEntailment evaluates whether premise strictly entails hypothesis.
// Returns ErrVerifierUnavailable if the backend is disabled or still warming up.
func (m *Manager) VerifyEntailment(ctx context.Context, premise, hypothesis string) (Verdict, error) {
	if m == nil {
		return Verdict{}, ErrVerifierUnavailable
	}
	p := strings.TrimSpace(premise)
	h := strings.TrimSpace(hypothesis)
	if p == "" || h == "" {
		return Verdict{}, ErrEmptyInput
	}
	m.mu.RLock()
	backend := m.backend
	closed := m.closed
	m.mu.RUnlock()
	if closed || backend == nil {
		return Verdict{}, ErrVerifierUnavailable
	}

	key := cacheKey(backend.ModelID(), p, h)
	now := time.Now()
	if v, ok := m.getCached(key, now); ok {
		v.Cached = true
		return v, nil
	}
	v, err := backend.VerifyEntailment(ctx, p, h)
	if err != nil {
		return Verdict{}, err
	}
	m.putCached(key, v, now)
	return v, nil
}

// IsEntailed evaluates (premise ⊢ hypothesis) against Manager's configured thresholds.
// Returns (entailed, evaluated, verdict, err): when backend is unavailable, evaluated is false
// so callers cleanly fall back to Tier 1 deterministic guards.
func (m *Manager) IsEntailed(ctx context.Context, premise, hypothesis string) (bool, bool, Verdict, error) {
	v, err := m.VerifyEntailment(ctx, premise, hypothesis)
	if err != nil {
		if errors.Is(err, ErrVerifierUnavailable) {
			return false, false, Verdict{}, nil
		}
		return false, false, Verdict{}, err
	}
	return v.IsEntailed(m.cfg.MinEntailment, m.cfg.MaxContradiction), true, v, nil
}

// Close releases underlying model/session resources.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	m.closed = true
	b := m.backend
	m.backend = nil
	m.mu.Unlock()
	if b != nil {
		return b.Close()
	}
	return nil
}

func cacheKey(modelID, premise, hypothesis string) string {
	sum := sha256.Sum256([]byte(modelID + "\x00" + premise + "\x00" + hypothesis))
	return hex.EncodeToString(sum[:])
}

// normalizePairForNLI prepares a (note quote, assistant claim) pair for standard MNLI models:
//  1. Strips non-factual assistant framing prefixes ("According to your notes, ...").
//  2. Aligns 2nd-person assistant pronouns ("Your favorite phone...") to 1st-person user note
//     perspective ("My favorite phone...") when the note is written in 1st person, so MNLI does
//     not treat "my" vs "your" as two different speakers.
func normalizePairForNLI(premise, hypothesis string) (string, string) {
	p := strings.TrimSpace(premise)
	h := strings.TrimSpace(hypothesis)
	if p == "" || h == "" {
		return p, h
	}
	h = stripAssistantFramingPrefix(h)
	if hasFirstPersonPronoun(p) && !hasFirstPersonPronoun(h) && hasSecondPersonPronoun(h) {
		h = mapSecondToFirstPerson(h)
	}
	return p, strings.TrimSpace(h)
}

var assistantFramingPrefixes = []string{
	"according to your saved notes,",
	"according to your notes,",
	"according to the saved notes,",
	"according to the notes,",
	"your saved notes state that ",
	"your notes state that ",
	"your notes say that ",
	"the saved notes state that ",
	"the notes state that ",
	"based on your saved notes,",
	"based on your notes,",
}

func stripAssistantFramingPrefix(s string) string {
	low := strings.ToLower(strings.TrimSpace(s))
	for _, pref := range assistantFramingPrefixes {
		if strings.HasPrefix(low, pref) {
			return strings.TrimSpace(s[len(pref):])
		}
	}
	return s
}

func hasFirstPersonPronoun(s string) bool {
	for _, f := range nliWords(s) {
		switch f {
		case "i", "my", "me", "mine", "myself", "im", "ive":
			return true
		}
	}
	return false
}

func hasSecondPersonPronoun(s string) bool {
	for _, f := range nliWords(s) {
		switch f {
		case "you", "your", "yours", "yourself", "youre", "youve":
			return true
		}
	}
	return false
}

func nliWords(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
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

func mapSecondToFirstPerson(s string) string {
	fields := strings.Fields(s)
	for i := 0; i < len(fields); i++ {
		raw := fields[i]
		lead := ""
		trail := ""
		core := raw
		for len(core) > 0 && !isASCIIAlphaNum(core[0]) {
			lead += core[:1]
			core = core[1:]
		}
		for len(core) > 0 && !isASCIIAlphaNum(core[len(core)-1]) {
			trail = core[len(core)-1:] + trail
			core = core[:len(core)-1]
		}
		low := strings.ToLower(core)
		repl := ""
		switch low {
		case "your":
			repl = "my"
		case "yours":
			repl = "mine"
		case "yourself":
			repl = "myself"
		case "you're", "youre":
			repl = "I'm"
		case "you":
			repl = "I"
			if i+1 < len(fields) && strings.EqualFold(strings.Trim(fields[i+1], ".,;:!?"), "are") {
				fields[i+1] = "am"
			}
		}
		if repl != "" {
			if len(core) > 0 && core[0] >= 'A' && core[0] <= 'Z' && repl[0] >= 'a' && repl[0] <= 'z' {
				repl = strings.ToUpper(repl[:1]) + repl[1:]
			}
			fields[i] = lead + repl + trail
		}
	}
	return strings.Join(fields, " ")
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '\''
}

func (m *Manager) getCached(key string, now time.Time) (Verdict, bool) {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	ent, ok := m.cache[key]
	if !ok || now.After(ent.expiresAt) {
		if ok {
			delete(m.cache, key)
		}
		return Verdict{}, false
	}
	return ent.verdict, true
}

func (m *Manager) putCached(key string, v Verdict, now time.Time) {
	m.cacheMu.Lock()
	defer m.cacheMu.Unlock()
	if len(m.cache) >= defaultCacheSize {
		for k, ent := range m.cache {
			if now.After(ent.expiresAt) || len(m.cache) >= defaultCacheSize {
				delete(m.cache, k)
				if len(m.cache) < defaultCacheSize/2 {
					break
				}
			}
		}
	}
	m.cache[key] = cachedVerdict{
		verdict:   v,
		expiresAt: now.Add(defaultCacheTTL),
	}
}
