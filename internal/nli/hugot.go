package nli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/backends"
	"github.com/knights-analytics/hugot/pipelines"
)

// HugotConfig configures a pure-Go ONNX NLI cross-encoder via knights-analytics/hugot.
type HugotConfig struct {
	ModelName    string // Hugging Face repo ID (e.g. "Xenova/nli-deberta-v3-xsmall")
	OnnxFilePath string // Optional ONNX relative path (e.g. "onnx/model_quantized.onnx")
	ModelDir     string // Optional local directory with pre-downloaded ONNX + tokenizer.json
	CacheDir     string // Directory where DownloadModel caches HF models
	Offline      bool   // When true, never fetch from Hugging Face; fail if not already cached
}

// HugotVerifier executes a 3-class NLI cross-encoder (contradiction / neutral / entailment)
// directly inside the Go binary using Hugot's pure-Go GoMLX backend (CGO_ENABLED=0).
type HugotVerifier struct {
	mu           sync.Mutex
	modelID      string
	session      *hugot.Session
	pipeline     *pipelines.ZeroShotClassificationPipeline
	entailIdx    int
	neutralIdx   int
	contraIdx    int
	closed       bool
	maxInputChar int
}

// NewHugotVerifier loads (and optionally downloads into CacheDir) an ONNX NLI model using
// hugot.NewGoSession (zero CGO, zero external runtime libraries).
func NewHugotVerifier(ctx context.Context, cfg HugotConfig) (*HugotVerifier, error) {
	modelName := strings.TrimSpace(cfg.ModelName)
	if modelName == "" {
		modelName = DefaultHugotModel
	}
	onnxPath := strings.TrimSpace(cfg.OnnxFilePath)
	if onnxPath == "" && modelName == DefaultHugotModel {
		onnxPath = DefaultHugotOnnxPath
	}

	modelDir := strings.TrimSpace(cfg.ModelDir)
	onnxFilename := filepath.Base(onnxPath)
	if onnxPath == "" {
		onnxFilename = ""
	}

	if modelDir == "" {
		cacheDir := strings.TrimSpace(cfg.CacheDir)
		if cacheDir == "" {
			return nil, errors.New("nli/hugot: cacheDir or modelDir is required")
		}
		if err := os.MkdirAll(cacheDir, 0o700); err != nil {
			return nil, fmt.Errorf("nli/hugot: mkdir cacheDir: %w", err)
		}
		cachedCandidate := expectedHugotModelDir(cacheDir, modelName)
		if hasLocalHugotModel(cachedCandidate, onnxFilename) {
			modelDir = cachedCandidate
		} else if cfg.Offline {
			return nil, fmt.Errorf("nli/hugot: model %s not cached in %s (offline mode)", modelName, cacheDir)
		} else {
			dlPath, err := downloadHFModelFiles(ctx, modelName, onnxPath, cachedCandidate)
			if err != nil {
				return nil, fmt.Errorf("nli/hugot: download %s: %w", modelName, err)
			}
			modelDir = dlPath
		}
	}

	session, err := hugot.NewGoSession(ctx)
	if err != nil {
		return nil, fmt.Errorf("nli/hugot: NewGoSession: %w", err)
	}

	pipeCfg := hugot.ZeroShotClassificationConfig{
		ModelPath:    modelDir,
		Name:         "nektar-nli",
		OnnxFilename: resolveOnnxFilename(modelDir, onnxFilename),
		Options: []hugot.ZeroShotClassificationOption{
			pipelines.WithLabels([]string{"entailed"}),
		},
	}
	pipe, err := hugot.NewPipeline(session, pipeCfg)
	if err != nil {
		_ = session.Destroy()
		return nil, fmt.Errorf("nli/hugot: NewPipeline(%s): %w", modelName, err)
	}

	entIdx, neuIdx, conIdx, err := resolveNLILabelIndices(pipe.Model.IDLabelMap)
	if err != nil {
		_ = session.Destroy()
		return nil, fmt.Errorf("nli/hugot: model %s label map: %w", modelName, err)
	}

	return &HugotVerifier{
		modelID:      modelName,
		session:      session,
		pipeline:     pipe,
		entailIdx:    entIdx,
		neutralIdx:   neuIdx,
		contraIdx:    conIdx,
		maxInputChar: 2048,
	}, nil
}

func (v *HugotVerifier) ModelID() string  { return v.modelID }
func (v *HugotVerifier) Provider() string { return "hugot" }

// VerifyEntailment runs a single (premise, hypothesis) pair through the loaded ONNX NLI encoder
// and returns full 3-class softmax probabilities for entailment, neutral, and contradiction.
func (v *HugotVerifier) VerifyEntailment(ctx context.Context, premise, hypothesis string) (Verdict, error) {
	p, h := normalizePairForNLI(premise, hypothesis)
	if p == "" || h == "" {
		return Verdict{}, ErrEmptyInput
	}
	if len(p) > v.maxInputChar {
		p = p[:v.maxInputChar]
	}
	if len(h) > v.maxInputChar {
		h = h[:v.maxInputChar]
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed || v.pipeline == nil || v.pipeline.Model == nil {
		return Verdict{}, ErrVerifierUnavailable
	}

	start := time.Now()
	batch := backends.NewBatch(1)
	defer func() { _ = batch.Destroy() }()

	backends.TokenizeInputPairs(batch, v.pipeline.Model.Tokenizer, [][2]string{{p, h}}, v.pipeline.Model.SeparatorToken)
	if err := backends.CreateInputTensors(batch, v.pipeline.Model); err != nil {
		return Verdict{}, fmt.Errorf("nli/hugot: create tensors: %w", err)
	}
	if err := backends.RunSessionOnBatch(ctx, batch, v.pipeline.BasePipeline); err != nil {
		return Verdict{}, fmt.Errorf("nli/hugot: inference: %w", err)
	}
	if len(batch.OutputValues) == 0 {
		return Verdict{}, errors.New("nli/hugot: empty model output")
	}
	rows, ok := batch.OutputValues[0].([][]float32)
	if !ok || len(rows) == 0 || len(rows[0]) < 2 {
		return Verdict{}, fmt.Errorf("nli/hugot: unexpected output shape %T", batch.OutputValues[0])
	}

	probs := softmaxFloat32(rows[0])
	verdict := Verdict{
		Model:     v.modelID,
		Provider:  "hugot",
		LatencyMs: max(int64(1), time.Since(start).Milliseconds()),
	}
	if v.entailIdx >= 0 && v.entailIdx < len(probs) {
		verdict.Entailment = probs[v.entailIdx]
	}
	if v.neutralIdx >= 0 && v.neutralIdx < len(probs) {
		verdict.Neutral = probs[v.neutralIdx]
	}
	if v.contraIdx >= 0 && v.contraIdx < len(probs) {
		verdict.Contradiction = probs[v.contraIdx]
	}
	verdict.Label = dominantNLILabel(verdict)
	return verdict, nil
}

// Close destroys the underlying Hugot pure-Go session.
func (v *HugotVerifier) Close() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil
	}
	v.closed = true
	v.pipeline = nil
	if v.session != nil {
		err := v.session.Destroy()
		v.session = nil
		return err
	}
	return nil
}

func resolveNLILabelIndices(idLabelMap map[int]string) (entail, neutral, contra int, err error) {
	entail, neutral, contra = -1, -1, -1
	for id, raw := range idLabelMap {
		lbl := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case strings.Contains(lbl, "entail"):
			entail = id
		case strings.Contains(lbl, "contradict") || strings.Contains(lbl, "not_entail"):
			contra = id
		case strings.Contains(lbl, "neutral"):
			neutral = id
		}
	}
	if entail < 0 {
		return -1, -1, -1, fmt.Errorf("no entailment label in id2label %v", idLabelMap)
	}
	if contra < 0 {
		// Fallback for binary/non-standard heads: pick first non-entailment slot.
		for id := range idLabelMap {
			if id != entail && id != neutral {
				contra = id
				break
			}
		}
	}
	return entail, neutral, contra, nil
}

func softmaxFloat32(logits []float32) []float64 {
	if len(logits) == 0 {
		return nil
	}
	maxVal := float64(logits[0])
	for _, x := range logits[1:] {
		if float64(x) > maxVal {
			maxVal = float64(x)
		}
	}
	exps := make([]float64, len(logits))
	sum := 0.0
	for i, x := range logits {
		e := math.Exp(float64(x) - maxVal)
		exps[i] = e
		sum += e
	}
	if sum == 0 {
		return exps
	}
	for i := range exps {
		exps[i] /= sum
	}
	return exps
}

func dominantNLILabel(v Verdict) string {
	switch {
	case v.Entailment >= v.Neutral && v.Entailment >= v.Contradiction:
		return "entailment"
	case v.Contradiction >= v.Neutral:
		return "contradiction"
	default:
		return "neutral"
	}
}

func expectedHugotModelDir(cacheDir, modelName string) string {
	sanitized := strings.ReplaceAll(modelName, "/", "_")
	return filepath.Join(cacheDir, sanitized)
}

func hasLocalHugotModel(dir, preferredOnnx string) bool {
	if _, err := os.Stat(filepath.Join(dir, "tokenizer.json")); err != nil {
		return false
	}
	return resolveOnnxFilename(dir, preferredOnnx) != ""
}

func resolveOnnxFilename(dir, preferred string) string {
	candidates := []string{}
	if preferred != "" {
		candidates = append(candidates, preferred, filepath.Join("onnx", preferred))
	}
	candidates = append(candidates,
		"model_quantized.onnx",
		filepath.Join("onnx", "model_quantized.onnx"),
		"model_int8.onnx",
		filepath.Join("onnx", "model_int8.onnx"),
		"model.onnx",
		filepath.Join("onnx", "model.onnx"),
	)
	for _, rel := range candidates {
		if st, err := os.Stat(filepath.Join(dir, rel)); err == nil && !st.IsDir() && st.Size() > 0 {
			return rel
		}
	}
	// Last resort: scan top-level and onnx/ subdirectory for any .onnx file.
	for _, sub := range []string{dir, filepath.Join(dir, "onnx")} {
		entries, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".onnx") {
				rel, rErr := filepath.Rel(dir, filepath.Join(sub, e.Name()))
				if rErr == nil {
					return rel
				}
				return e.Name()
			}
		}
	}
	return ""
}

// downloadHFModelFiles fetches required ONNX + tokenizer files directly from Hugging Face
// using atomic tmp->close->rename writes (avoiding go-huggingface's Windows .lock removal bug).
func downloadHFModelFiles(ctx context.Context, modelName, onnxRelPath, destDir string) (string, error) {
	if strings.TrimSpace(onnxRelPath) == "" {
		onnxRelPath = "onnx/model.onnx"
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return "", err
	}
	client := &http.Client{Timeout: 5 * time.Minute}
	required := []struct {
		remote string
		local  string
	}{
		{remote: "config.json", local: "config.json"},
		{remote: "tokenizer.json", local: "tokenizer.json"},
		{remote: onnxRelPath, local: filepath.Base(onnxRelPath)},
	}
	optional := []struct {
		remote string
		local  string
	}{
		{remote: "tokenizer_config.json", local: "tokenizer_config.json"},
		{remote: "special_tokens_map.json", local: "special_tokens_map.json"},
	}

	fetchOne := func(remotePath, localName string) error {
		dst := filepath.Join(destDir, localName)
		if st, err := os.Stat(dst); err == nil && !st.IsDir() && st.Size() > 0 {
			return nil
		}
		u := fmt.Sprintf("https://huggingface.co/%s/resolve/main/%s", strings.Trim(modelName, "/"), strings.TrimLeft(remotePath, "/"))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "nektar-nli/0.1")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, remotePath)
		}
		tmpFile, err := os.CreateTemp(destDir, localName+".*.tmp")
		if err != nil {
			return err
		}
		tmpPath := tmpFile.Name()
		_, copyErr := io.Copy(tmpFile, resp.Body)
		closeErr := tmpFile.Close()
		if copyErr != nil {
			_ = os.Remove(tmpPath)
			return copyErr
		}
		if closeErr != nil {
			_ = os.Remove(tmpPath)
			return closeErr
		}
		if err := os.Rename(tmpPath, dst); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		return nil
	}

	for _, f := range required {
		if err := fetchOne(f.remote, f.local); err != nil {
			return "", err
		}
	}
	for _, f := range optional {
		_ = fetchOne(f.remote, f.local)
	}
	return destDir, nil
}
