package nli

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// ErrHugotBuildDisabled is returned in default builds compiled without `-tags nli_hugot`.
var ErrHugotBuildDisabled = errors.New("nli/hugot: embedded ONNX/GoMLX runtime disabled in default build (rebuild with -tags nli_hugot or use NEKTAR_NLI_PROVIDER=ollama)")

// HugotConfig configures a pure-Go ONNX NLI cross-encoder via knights-analytics/hugot.
type HugotConfig struct {
	ModelName    string // Hugging Face repo ID (e.g. "Xenova/nli-deberta-v3-xsmall")
	OnnxFilePath string // Optional ONNX relative path (e.g. "onnx/model_quantized.onnx")
	ModelDir     string // Optional local directory with pre-downloaded ONNX + tokenizer.json
	CacheDir     string // Directory where DownloadModel caches HF models
	Offline      bool   // When true, never fetch from Hugging Face; fail if not already cached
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
