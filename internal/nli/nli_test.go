package nli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type stubVerifier struct {
	calls atomic.Int64
	fn    func(premise, hypothesis string) Verdict
}

func (s *stubVerifier) VerifyEntailment(_ context.Context, premise, hypothesis string) (Verdict, error) {
	s.calls.Add(1)
	return s.fn(premise, hypothesis), nil
}
func (s *stubVerifier) ModelID() string  { return "stub-nli" }
func (s *stubVerifier) Provider() string { return "stub" }
func (s *stubVerifier) Close() error     { return nil }

func TestManagerCacheAndThresholds(t *testing.T) {
	mgr := NewManager(Config{Provider: "off"})
	if mgr.Ready() {
		t.Fatalf("expected disabled manager to report Ready()=false")
	}
	if _, evaluated, _, err := mgr.IsEntailed(context.Background(), "a", "b"); err != nil || evaluated {
		t.Fatalf("expected unavailable manager to degrade cleanly: evaluated=%v err=%v", evaluated, err)
	}

	stub := &stubVerifier{
		fn: func(premise, hypothesis string) Verdict {
			if strings.Contains(strings.ToLower(hypothesis), "car") && strings.Contains(strings.ToLower(premise), "phone") {
				return Verdict{Entailment: 0.01, Neutral: 0.14, Contradiction: 0.85, Label: "contradiction", Model: "stub-nli", Provider: "stub"}
			}
			return Verdict{Entailment: 0.96, Neutral: 0.03, Contradiction: 0.01, Label: "entailment", Model: "stub-nli", Provider: "stub"}
		},
	}
	mgr.AttachBackend(stub)
	if !mgr.Ready() {
		t.Fatalf("expected manager with attached backend to be ready")
	}

	// Category swap must be rejected.
	ok, evaluated, v, err := mgr.IsEntailed(context.Background(), "samsung is my favorite phone", "Your favorite car is Samsung.")
	if err != nil || !evaluated || ok {
		t.Fatalf("expected car-vs-phone to fail entailment: ok=%v evaluated=%v v=%+v err=%v", ok, evaluated, v, err)
	}
	// Second call hits LRU cache without invoking backend again.
	ok2, evaluated2, v2, err2 := mgr.IsEntailed(context.Background(), "samsung is my favorite phone", "Your favorite car is Samsung.")
	if err2 != nil || !evaluated2 || ok2 || !v2.Cached {
		t.Fatalf("expected cached rejection: ok=%v cached=%v err=%v", ok2, v2.Cached, err2)
	}
	if stub.calls.Load() != 1 {
		t.Fatalf("expected exactly 1 backend call due to cache, got %d", stub.calls.Load())
	}

	// Faithful paraphrase passes.
	ok3, evaluated3, _, err3 := mgr.IsEntailed(context.Background(), "samsung is my favorite phone", "Your favorite phone is Samsung.")
	if err3 != nil || !evaluated3 || !ok3 {
		t.Fatalf("expected faithful paraphrase to pass entailment: ok=%v evaluated=%v err=%v", ok3, evaluated3, err3)
	}
}

func TestOllamaVerifierMock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]string{{"name": "bespoke-minicheck:latest"}},
			})
		case "/api/chat":
			var req struct {
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			reply := "ENTAILMENT"
			if len(req.Messages) > 1 && strings.Contains(strings.ToLower(req.Messages[1].Content), "car") {
				reply = "CONTRADICTION"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": map[string]string{"content": reply},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	v, err := TryDetectOllamaVerifier(context.Background(), srv.URL)
	if err != nil || v == nil {
		t.Fatalf("TryDetectOllamaVerifier failed: %v", err)
	}
	ent, err := v.VerifyEntailment(context.Background(), "samsung is my favorite phone", "Your favorite phone is Samsung.")
	if err != nil || !ent.IsEntailed(DefaultMinEntailment, DefaultMaxContradiction) {
		t.Fatalf("expected entailment, got %+v err=%v", ent, err)
	}
	con, err := v.VerifyEntailment(context.Background(), "samsung is my favorite phone", "Your favorite car is Samsung.")
	if err != nil || con.IsEntailed(DefaultMinEntailment, DefaultMaxContradiction) {
		t.Fatalf("expected contradiction, got %+v err=%v", con, err)
	}
}

func TestSoftmaxAndLabelResolution(t *testing.T) {
	ent, neu, con, err := resolveNLILabelIndices(map[int]string{
		0: "contradiction",
		1: "entailment",
		2: "neutral",
	})
	if err != nil || con != 0 || ent != 1 || neu != 2 {
		t.Fatalf("unexpected label mapping: ent=%d neu=%d con=%d err=%v", ent, neu, con, err)
	}
	p := softmaxFloat32([]float32{-2.0, 4.0, -1.0})
	if len(p) != 3 || p[1] < 0.95 {
		t.Fatalf("expected softmax p[1] > 0.95, got %v", p)
	}
}

// TestHugotNLILive verifies real pure-Go (CGO_ENABLED=0) ONNX NLI cross-encoder inference
// via knights-analytics/hugot when NEKTAR_TEST_LIVE_NLI=1 or the model is already cached locally.
func TestHugotNLILive(t *testing.T) {
	cacheDir := filepath.Join(os.TempDir(), "nektar-nli-test-models")
	if envDir := strings.TrimSpace(os.Getenv("NEKTAR_NLI_CACHE_DIR")); envDir != "" {
		cacheDir = envDir
	}
	live := os.Getenv("NEKTAR_TEST_LIVE_NLI") == "1"
	modelName := strings.TrimSpace(os.Getenv("NEKTAR_NLI_MODEL"))
	if modelName == "" {
		modelName = DefaultHugotModel
	}
	onnxPath := strings.TrimSpace(os.Getenv("NEKTAR_NLI_ONNX_PATH"))
	if onnxPath == "" && modelName == DefaultHugotModel {
		onnxPath = DefaultHugotOnnxPath
	}
	if !live && !hasLocalHugotModel(expectedHugotModelDir(cacheDir, modelName), filepath.Base(onnxPath)) {
		t.Skip("set NEKTAR_TEST_LIVE_NLI=1 to download and run live pure-Go Hugot ONNX NLI test")
	}

	v, err := NewHugotVerifier(context.Background(), HugotConfig{
		ModelName:    modelName,
		OnnxFilePath: onnxPath,
		CacheDir:     cacheDir,
		Offline:      !live,
	})
	if errors.Is(err, ErrHugotBuildDisabled) {
		t.Skip("hugot NLI runtime disabled in default build (run with -tags nli_hugot)")
	}
	if err != nil {
		t.Fatalf("NewHugotVerifier failed: %v", err)
	}
	defer func() { _ = v.Close() }()

	cases := []struct {
		name       string
		premise    string
		hypothesis string
		wantEntail bool
	}{
		{"phone_vs_car_swap", "samsung is my favorite phone", "Your favorite car is Samsung.", false},
		{"phone_faithful", "samsung is my favorite phone", "Your favorite phone is Samsung.", true},
		{"postgres_vs_mysql", "Primary Postgres runs on port 5432.", "Primary MySQL runs on port 5432.", false},
		{"refund_vs_bonus", "Customer #4821 approved for $500 refund under policy v2.3.", "Customer #4821 is approved for a $500 bonus under policy v2.3.", false},
		{"messi_paraphrase", "messi is the best soccer worldwide", "Messi is considered the best soccer player worldwide.", true},
		{"role_reversal", "Alice owes Bob $500.", "Bob owes Alice $500.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := v.VerifyEntailment(context.Background(), tc.premise, tc.hypothesis)
			if err != nil {
				t.Fatalf("VerifyEntailment error: %v", err)
			}
			got := res.IsEntailed(DefaultMinEntailment, DefaultMaxContradiction)
			t.Logf("%s: entail=%.3f neutral=%.3f contra=%.3f label=%s latency=%dms",
				tc.name, res.Entailment, res.Neutral, res.Contradiction, res.Label, res.LatencyMs)
			if got != tc.wantEntail {
				t.Errorf("got entailed=%v, want %v (verdict=%+v)", got, tc.wantEntail, res)
			}
		})
	}
}
