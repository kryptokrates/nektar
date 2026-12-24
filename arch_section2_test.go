package nektar_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var bannedSection2ImportSubstrings = []string{
	"openai",
	"anthropic",
	"generative-ai",
	"genai",
	"ollama",
	"cohere",
	"hugot",
	"chromem",
	"qdrant",
	"weaviate",
	"milvus",
	"pinecone",
	"pgvector",
	"faiss",
	"hnsw",
	"langchain",
	"llamaindex",
	"transformers",
	"onnxruntime",
	"jdkato/prose",
	"gonum.org/v1/gonum/mat",
	"archive/zip",
}

var section2PureFormalPkgs = map[string]bool{
	"reasoning":  true,
	"policy":     true,
	"render":     true,
	"shellcanon": true,
	"glasswall":  true,
	"ilangpack":  true,
}

func walkSection2ProdGoFiles(t *testing.T, roots []string, fn func(relPath string, f *ast.File)) {
	t.Helper()
	fset := token.NewFileSet()
	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "testdata", "node_modules", "ui_dist":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			f, pErr := parser.ParseFile(fset, path, nil, 0)
			if pErr != nil {
				t.Errorf("parse %s: %v", path, pErr)
				return nil
			}
			fn(filepath.ToSlash(path), f)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}

// TestArchSection2NoStochasticEmbeddingOrLLMImports mechanically enforces arXiv:2506.13246v1 §2:
// zero LLM SDKs, neural embedding libraries, or vector DB imports, and zero time.Now() inside pure formal packages.
func TestArchSection2NoStochasticEmbeddingOrLLMImports(t *testing.T) {
	walkSection2ProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, f *ast.File) {
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			low := strings.ToLower(p)
			for _, bad := range bannedSection2ImportSubstrings {
				if strings.Contains(low, bad) {
					t.Errorf("%s: forbidden stochastic/LLM/vector-DB import %q (matched %q; violates arXiv:2506.13246v1 §2)", relPath, p, bad)
				}
			}
		}

		rest, ok := strings.CutPrefix(relPath, "internal/")
		if !ok {
			return
		}
		pkg, _, _ := strings.Cut(rest, "/")
		if !section2PureFormalPkgs[pkg] {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && sel.Sel.Name == "Now" {
				t.Errorf("%s: forbidden wall-clock time.Now() in pure formal package %q (violates arXiv:2506.13246v1 §2 repeatability)", relPath, pkg)
			}
			return true
		})
	})
}
