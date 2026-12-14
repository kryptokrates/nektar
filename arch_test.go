package nektar_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const moduleInternalPrefix = "github.com/kryptokrates/nektar/internal/"

// packageLayer defines Nektar's directed architectural layering for internal/* packages.
// A package in layer L may only import internal/* packages in layers <= L.
var packageLayer = map[string]int{
	// Layer 0: foundational leaf packages (core must have zero internal/* imports).
	"buildinfo":   0,
	"capmanifest": 0,
	"core":        0,
	"eventbus":    0,
	"store":       0,
	"telemetry":   0,

	// Layer 1: domain primitives, cryptography, policy, reasoning, wallet custody.
	"artifactsig": 1,
	"autonomy":    1,
	"contracts":   1,
	"policy":      1,
	"reasoning":   1,
	"render":      1,
	"lattice":     1,
	"spendpolicy": 1,
	"wallet":      1,
	"bstack":      1,
	"fabric":      1,

	// Layer 2: chain, storage repositories, backup, shared testkit, offline receipt verifier.
	"chain":      2,
	"backup":     2,
	"memrepo":    2,
	"testkit":    2,
	"verifycore": 2,

	// Layer 3: core domain services and network planes.
	"memory":    3,
	"discovery": 3,
	"hub":       3,

	// Layer 4: Formal Law Book & Paid Verdict Store (DisclosureSale + BRC-105).
	"verdictstore": 4,

	// Layer 5: HTTP / MCP / dashboard transport.
	"server": 5,

	// Layer 6: end-to-end integration tests.
	"e2e": 6,
}

var allowedPrivateKeyPkgs = map[string]bool{
	"core":      true,
	"wallet":    true,
	"bstack":    true,
	"contracts": true,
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
				if d.Name() == "ui_dist" || d.Name() == "testdata" {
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
			if srcPkg == "core" {
				t.Errorf("%s: foundational leaf internal/core must not import internal/%s", relPath, dstPkg)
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
		"PrivateKey":         true,
		"PrivateKeyFromBytes": true,
		"NewPrivateKey":      true,
		"PrivKeyFromBytes":   true,
		"GeneratePrivateKey": true,
	}
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, f *ast.File) {
		if pkg := internalPkgName(relPath); allowedPrivateKeyPkgs[pkg] {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if ok && (id.Name == "ec" || id.Name == "dsecp") && forbiddenKeySel[sel.Sel.Name] {
				t.Errorf("%s: raw %s.%s reference outside allowed key-custody packages", relPath, id.Name, sel.Sel.Name)
			}
			return true
		})
	})
}

func TestArchNoUnexpectedExecInServer(t *testing.T) {
	// Only sibling daemon startup may invoke os/exec inside internal/server.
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
		// Robot Judge Glass Wall purity bans (v0.4): zero neural NLP, scraping, IDE docking, or vector search.
		"github.com/tsawler/prose",
		"github.com/speakeasy-api/agenthooks",
		"github.com/baum-ai/goredact",
		"github.com/yuin/goldmark",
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
					t.Errorf("%s: forbidden removed dependency %q (violates Robot Judge purity boundary)", relPath, p)
				}
			}
			// Glass Wall invariant: formal logic, policy, lattice, render, capmanifest, spendpolicy, and offline verifycore packages must never make outbound HTTP calls.
			// Only policy/denylist.go may import net/http solely to format RFC 7725 HTTP 451 responses.
			if (pkg == "reasoning" || pkg == "policy" || pkg == "lattice" || pkg == "render" || pkg == "verifycore" || pkg == "capmanifest" || pkg == "spendpolicy") && p == "net/http" && relPath != "internal/policy/denylist.go" {
				t.Errorf("%s: forbidden net/http import inside deterministic formal/offline core internal/%s", relPath, pkg)
			}
			// Offline WASM invariant: verifycore must never import live bdns/bfinger network resolvers.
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

// TestArchGuardedBEEFParsing enforces 1BSV Paper 008 §3 (Gate G1): every production wire BEEF parser
// must route through github.com/lightwebinc/bcommon/guard.ParseBEEF so malicious Merkle paths cannot
// trigger unbounded allocations / OOM process kills.
func TestArchGuardedBEEFParsing(t *testing.T) {
	forbidden := map[string]bool{
		"ParseBeef":                 true,
		"NewBeefFromBytes":          true,
		"NewBeefFromAtomicBytes":    true,
		"NewTransactionFromBEEF":    true,
		"NewTransactionFromBEEFHex": true,
		"NewMerklePathFromBinary":   true,
	}
	walkProdGoFiles(t, []string{"internal", "cmd", "module", "pkg", "examples"}, func(relPath string, f *ast.File) {
		if internalPkgName(relPath) == "testkit" {
			return
		}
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
