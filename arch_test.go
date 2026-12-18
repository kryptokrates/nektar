package nektar_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const moduleInternalPrefix = "github.com/kryptokrates/nektar/internal/"

// packageLayer defines Nektar's directed architectural layering for Robot Judge internal/* packages.
// Foundational verifiable storage, crypto, wallet, chain, memrepo, lattice, and hub packages live in nektar-core.
var packageLayer = map[string]int{
	// Layer 0: foundational Robot Judge capability manifest.
	"capmanifest": 0,

	// Layer 1: deterministic Datalog reasoning, PolicyDAG, Output-as-a-Compiler, spend policy, iLang compiler packs.
	"ilangpack":   1,
	"policy":      1,
	"reasoning":   1,
	"render":      1,
	"spendpolicy": 1,

	// Layer 2: offline single-engine Robot Judge receipt & Law Book verifier (compiled to verifycore.wasm).
	"verifycore": 2,

	// Layer 3: Robot Judge domain service wrapping nektar-core/memengine.
	"memory": 3,

	// Layer 4: Formal Law Book & Paid Verdict Store (DisclosureSale + BRC-105).
	"verdictstore": 4,

	// Layer 5: HTTP / MCP / dashboard transport.
	"server": 5,

	// Layer 6: end-to-end integration tests.
	"e2e": 6,
}

func walkProdGoFiles(t *testing.T, roots []string, fn func(relPath string, f *ast.File)) {
	t.Helper()
	fset := token.NewFileSet()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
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

func internalPkgName(relPath string) string {
	rest, ok := strings.CutPrefix(relPath, "internal/")
	if !ok {
		return ""
	}
	pkg, _, _ := strings.Cut(rest, "/")
	return pkg
}

func TestArchLayerBoundaries(t *testing.T) {
	walkProdGoFiles(t, []string{"internal"}, func(relPath string, f *ast.File) {
		srcPkg := internalPkgName(relPath)
		srcLayer, ok := packageLayer[srcPkg]
		if !ok {
			t.Errorf("%s: internal/%s is not registered in packageLayer (arch_test.go)", relPath, srcPkg)
			return
		}
		for _, imp := range f.Imports {
			target := strings.Trim(imp.Path.Value, `"`)
			dstPkg, isInternal := strings.CutPrefix(target, moduleInternalPrefix)
			if !isInternal {
				continue
			}
			dstPkg, _, _ = strings.Cut(dstPkg, "/")
			if dstPkg == srcPkg {
				continue
			}
			dstLayer, known := packageLayer[dstPkg]
			if !known {
				t.Errorf("%s: imports unregistered internal/%s", relPath, dstPkg)
				continue
			}
			if dstLayer > srcLayer {
				t.Errorf("%s: layer violation — internal/%s (L%d) must not import internal/%s (L%d)",
					relPath, srcPkg, srcLayer, dstPkg, dstLayer)
			}
		}
	})
}

func TestArchKeyCustodyBoundary(t *testing.T) {
	forbiddenKeySel := map[string]bool{
		"PrivateKey":          true,
		"PrivateKeyFromBytes": true,
		"NewPrivateKey":       true,
		"PrivKeyFromBytes":    true,
		"GeneratePrivateKey":  true,
	}
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if ok && (id.Name == "ec" || id.Name == "dsecp") && forbiddenKeySel[sel.Sel.Name] {
				t.Errorf("%s: raw %s.%s reference outside nektar-core key-custody packages", relPath, id.Name, sel.Sel.Name)
			}
			return true
		})
	})
}

func TestArchNoUnexpectedExecInServer(t *testing.T) {
	allowedExecFiles := map[string]bool{
		"internal/server/http_network.go": true,
	}
	walkProdGoFiles(t, []string{"internal/server"}, func(relPath string, f *ast.File) {
		if allowedExecFiles[relPath] {
			return
		}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == "os/exec" {
				t.Errorf("%s: forbidden os/exec import inside HTTP/MCP server package", relPath)
			}
		}
	})
}

func TestArchForbiddenImportsAndSymbols(t *testing.T) {
	forbiddenImports := []string{
		"github.com/cedar-policy/cedar-go",
		"github.com/consensys/gnark",
		"github.com/tetratelabs/wazero",
		"github.com/google/go-sev-guest",
		"github.com/odvcencio/gotreesitter",
		"github.com/knights-analytics/hugot",
		// Robot Judge Glass Wall purity bans (v0.4+): zero neural NLP, scraping, Markdown sync, IDE docking, or vector search.
		"github.com/tsawler/prose",
		"github.com/speakeasy-api/agenthooks",
		"github.com/baum-ai/goredact",
		"github.com/yuin/goldmark",
		"github.com/kryptokrates/nektar-memory",
		"github.com/kryptokrates/nektar/internal/vector",
		"github.com/kryptokrates/nektar/internal/extract",
		"github.com/kryptokrates/nektar/internal/importer",
		"github.com/kryptokrates/nektar/internal/ingest",
		"github.com/kryptokrates/nektar/internal/mdsync",
		"github.com/kryptokrates/nektar/internal/hooks",
		"github.com/kryptokrates/nektar/internal/dock",
		"github.com/kryptokrates/nektar/internal/market",
	}
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, f *ast.File) {
		pkg := internalPkgName(relPath)
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbiddenImports {
				if p == bad || strings.HasPrefix(p, bad+"/") {
					t.Errorf("%s: forbidden dependency %q (violates Robot Judge purity boundary)", relPath, p)
				}
			}
			// Glass Wall invariant: formal logic, policy, render, capmanifest, spendpolicy, ilangpack, and offline verifycore packages must never make outbound HTTP calls.
			if (pkg == "reasoning" || pkg == "policy" || pkg == "render" || pkg == "verifycore" || pkg == "capmanifest" || pkg == "spendpolicy" || pkg == "ilangpack") && p == "net/http" {
				t.Errorf("%s: forbidden net/http import inside deterministic formal/offline core internal/%s", relPath, pkg)
			}
			if pkg == "verifycore" && (p == "github.com/lightwebinc/bdns" || strings.HasPrefix(p, "github.com/lightwebinc/bdns/")) {
				t.Errorf("%s: forbidden live bdns import inside strictly offline internal/verifycore", relPath)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if ok && id.Name == "http" && sel.Sel.Name == "DefaultClient" {
				t.Errorf("%s: forbidden http.DefaultClient (use core.SafeHTTPClientForNetwork or explicit timeout client)", relPath)
			}
			return true
		})
	})
}

func TestArchGuardedBEEFParsing(t *testing.T) {
	forbidden := map[string]bool{
		"ParseBeef":                 true,
		"NewBeefFromBytes":          true,
		"NewBeefFromAtomicBytes":    true,
		"NewTransactionFromBEEF":    true,
		"NewTransactionFromBEEFHex": true,
		"NewMerklePathFromBinary":   true,
	}
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if ok && id.Name == "transaction" && forbidden[sel.Sel.Name] {
				t.Errorf("%s: unguarded transaction.%s violates 1BSV Paper 008 §3 (use guard.ParseBEEF)", relPath, sel.Sel.Name)
			}
			return true
		})
	})
}

// TestArchVerifyWasmImportGraphFrozen locks the transitive import graph of the single-engine
// browser verifier (`GOOS=js GOARCH=wasm go list -tags nektar_lite -deps ./cmd/verifywasm`)
// so the ~210 KiB Brotli headroom under the 5.50 MiB budget in site/verify/size-budget.mjs
// cannot silently erode via accidental package imports.
func TestArchVerifyWasmImportGraphFrozen(t *testing.T) {
	cmd := exec.Command("go", "list", "-tags", "nektar_lite", "-deps", "./cmd/verifywasm")
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -tags nektar_lite -deps ./cmd/verifywasm (js/wasm): %v\n%s", err, string(out))
	}

	allowedOwn := map[string]bool{
		"github.com/kryptokrates/nektar/cmd/verifywasm":       true,
		"github.com/kryptokrates/nektar/internal/policy":      true,
		"github.com/kryptokrates/nektar/internal/reasoning":   true,
		"github.com/kryptokrates/nektar/internal/render":      true,
		"github.com/kryptokrates/nektar/internal/verifycore":  true,
		"github.com/kryptokrates/nektar-core/archive":         true,
		"github.com/kryptokrates/nektar-core/artifactsig":     true,
		"github.com/kryptokrates/nektar-core/buildinfo":       true,
		"github.com/kryptokrates/nektar-core/contracts":       true,
		"github.com/kryptokrates/nektar-core/core":            true,
		"github.com/kryptokrates/nektar-core/guard":           true,
		"github.com/kryptokrates/nektar-core/lattice":         true,
		"github.com/kryptokrates/nektar-core/receipt":         true,
	}
	forbiddenTransitive := []string{
		"modernc.org/sqlite",
		"database/sql", // note: database/sql/driver is pulled by google/uuid, but full database/sql must remain excluded
		"text/template",
		"html/template",
		"os/exec",
		"github.com/lightwebinc/bdns",
		"github.com/lightwebinc/bstack",
		"github.com/modelcontextprotocol/go-sdk",
		"github.com/kryptokrates/nektar-memory",
		"github.com/consensys/gnark",
		"github.com/cedar-policy/cedar-go",
		"github.com/tetratelabs/wazero",
	}

	deps := strings.Fields(string(out))
	const maxTransitivePackages = 285
	if len(deps) > maxTransitivePackages {
		t.Errorf("verifycore.wasm (-tags nektar_lite) transitive package count grew to %d (max %d) — audit newly linked imports before raising ceiling", len(deps), maxTransitivePackages)
	}
	for _, dep := range deps {
		if strings.HasPrefix(dep, "github.com/kryptokrates/nektar/") || strings.HasPrefix(dep, "github.com/kryptokrates/nektar-core/") {
			if !allowedOwn[dep] {
				t.Errorf("verifycore.wasm (-tags nektar_lite) imported unapproved internal package %q — keep WASM verifier import graph frozen", dep)
			}
		}
		for _, bad := range forbiddenTransitive {
			if dep == bad || (bad != "database/sql" && strings.HasPrefix(dep, bad+"/")) {
				t.Errorf("verifycore.wasm (-tags nektar_lite) pulled forbidden dependency %q", dep)
			}
		}
	}
}

// TestArchFileSizeRatchet prevents production Go files from regrowing into unmaintainable mega-files.
// Hard ceiling: zero production .go files >= 1200 LOC.
// New-file ceiling: <= 750 LOC unless pinned in legacyFileLineCeilings (ratchet only tightens over time).
func TestArchFileSizeRatchet(t *testing.T) {
	const (
		hardMaxProdLines    = 1200
		defaultMaxProdLines = 750
	)
	legacyFileLineCeilings := map[string]int{
		"cmd/nektar/gate_cmd.go":                   783,
		"internal/memory/audit_bundle.go":          812,
		"internal/memory/hub_offers_query.go":      775,
		"internal/memory/keyring_eval.go":          870,
		"internal/memory/lawbook.go":               1009,
		"internal/memory/service_judge_law.go":     817,
		"internal/memory/spend_vault.go":           982,
		"internal/reasoning/proof.go":              857,
		"internal/server/mcp_bridge.go":            1004,
		"internal/server/tools_registry_doctor.go": 879,
		"internal/spendpolicy/allowance.go":        1106,
		"internal/spendpolicy/policy_record.go":    879,
		"internal/verifycore/lawbook_zip.go":       827,
	}

	seen := make(map[string]bool, len(legacyFileLineCeilings))
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, _ *ast.File) {
		raw, err := os.ReadFile(relPath)
		if err != nil {
			t.Errorf("read %s: %v", relPath, err)
			return
		}
		lines := bytes.Count(raw, []byte("\n"))
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			lines++
		}
		if lines >= hardMaxProdLines {
			t.Errorf("%s: %d lines hits hard mega-file ceiling (>= %d LOC); split by domain responsibility", relPath, lines, hardMaxProdLines)
			return
		}
		if ceiling, pinned := legacyFileLineCeilings[relPath]; pinned {
			seen[relPath] = true
			if lines > ceiling {
				t.Errorf("%s: %d lines exceeds ratcheted ceiling %d LOC; extract cohesive helper file instead of growing legacy file", relPath, lines, ceiling)
			}
			if lines <= defaultMaxProdLines {
				t.Errorf("%s: shrunk to %d lines (<= %d); remove from legacyFileLineCeilings to tighten ratchet", relPath, lines, defaultMaxProdLines)
			}
			return
		}
		if lines > defaultMaxProdLines {
			t.Errorf("%s: %d lines exceeds default new-file cap (%d LOC); split into focused files", relPath, lines, defaultMaxProdLines)
		}
	})
	for relPath := range legacyFileLineCeilings {
		if !seen[relPath] {
			t.Errorf("%s: stale entry in legacyFileLineCeilings (file removed/renamed); delete it to tighten ratchet", relPath)
		}
	}
}
