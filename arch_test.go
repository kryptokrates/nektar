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

// packageLayer defines Nektar's directed architectural layering for Rules internal/* packages.
// Foundational verifiable storage, crypto, wallet, chain, memrepo, lattice, and hub packages live in nektar-core.
var packageLayer = map[string]int{
	// Layer 0: pure-Go shell AST canonicalizer, peer-auth IPC transport helper, and Prometheus text scraper.
	"shellcanon": 0,
	"ipcutil":    0,
	"promscrape": 0,

	// Layer 1: deterministic Datalog reasoning, PolicyDAG, Output-as-a-Compiler, iLang compiler packs, 3-Zone GlassWall.
	"glasswall": 1,
	"ilangpack": 1,
	"policy":    1,
	"reasoning": 1,
	"render":    1,

	// Layer 2: offline single-engine verifier & decoupled Live Oracle offer store.
	"verifycore": 2,
	"offers":     2,

	// Layer 3: Rules domain service & offline reproducible eval suites wrapping nektar-core/memengine.
	"judge":     3,
	"evalsuite": 3,

	// Layer 4: Formal Rules & Live Oracle Store (BRC-105).
	"verdictstore": 4,

	// Layer 5: HTTP / MCP server transport, Cobra CLI scaffolding & optional Rule Authoring NLP.
	"server":    5,
	"cli":       5,
	"authornlp": 5,

	// Layer 6: end-to-end integration tests.
	"e2e": 6,
}

// TestArchNoNewPolicyOrMemorySidecarJSON prevents silent introduction of unhashed JSON sidecars
// outside the explicit OS/IPC/runtime allowlist.
func TestArchNoNewPolicyOrMemorySidecarJSON(t *testing.T) {
	allowed := map[string]bool{
		"glass-wall.json": true, "glass-wall-learned.json": true, "discipline.json": true,
		"gate-triggers.json": true, "daemon.json": true, "active-daemon.json": true,
		"spend-guard.json": true, "active-profile.json": true,
		"api-tokens.json": true, "handle-recovery.json": true, "identity.json": true,
		"manifest.json": true, "proof.json": true, "nektar-overlay-schema.json": true,
		"backups-bstore-index.json": true, "payee-settled.json": true, "gasp-cursors.json": true,
	}
	walkProdGoFiles(t, []string{"internal", "cmd"}, func(relPath string, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			bl, ok := n.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				return true
			}
			s := strings.Trim(bl.Value, `"`)
			if strings.HasPrefix(s, "/.nektar/") && strings.HasSuffix(s, ".json") {
				base := filepath.Base(s)
				if !allowed[base] {
					t.Errorf("%s: new ~/.nektar JSON sidecar %q — persist policy/memory as signed fragments instead", relPath, s)
				}
			}
			return true
		})
	})
}

// TestArchNoSyntheticMDPaths forbids fake filename synthesis in production fragment write paths.
func TestArchNoSyntheticMDPaths(t *testing.T) {
	forbidden := []string{"facts/%04d.md", "note-%d.md", "memory/notes/inline-", "rules/ilang_", "vault/secret-"}
	walkProdGoFiles(t, []string{"internal", "cmd"}, func(relPath string, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			bl, ok := n.(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				return true
			}
			for _, bad := range forbidden {
				if strings.Contains(bl.Value, bad) {
					t.Errorf("%s: forbidden synthetic .md path literal %q — address Memory Fragments by (space, seq, hdp)", relPath, bad)
				}
			}
			return true
		})
	})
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
		"github.com/knights-analytics/hugot",
		// Rules Glass Wall purity bans (v0.4+): zero neural NLP, scraping, Markdown sync, IDE docking, or vector search.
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
	allowedTreeSitterInShellCanon := map[string]bool{
		"github.com/odvcencio/gotreesitter":                     true,
		"github.com/odvcencio/gotreesitter/grammars/powershell": true,
		"github.com/odvcencio/gotreesitter/grammars/python":     true,
		"github.com/odvcencio/gotreesitter/grammars/javascript": true,
	}
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg", "examples"}, func(relPath string, f *ast.File) {
		pkg := internalPkgName(relPath)
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == "github.com/odvcencio/gotreesitter" || strings.HasPrefix(p, "github.com/odvcencio/gotreesitter/") {
				if pkg != "shellcanon" || !allowedTreeSitterInShellCanon[p] {
					t.Errorf("%s: gotreesitter import %q forbidden (only internal/shellcanon may import standalone grammars/{powershell,python,javascript}; never the 200-language grammars bundle)", relPath, p)
				}
			}
			for _, bad := range forbiddenImports {
				if p == bad || strings.HasPrefix(p, bad+"/") {
					t.Errorf("%s: forbidden dependency %q (violates Rules purity boundary)", relPath, p)
				}
			}
			// Glass Wall invariant: formal logic, policy, render, shellcanon, glasswall, ilangpack, offers, and offline verifycore packages must never make outbound HTTP calls.
			if (pkg == "reasoning" || pkg == "policy" || pkg == "render" || pkg == "verifycore" || pkg == "shellcanon" || pkg == "glasswall" || pkg == "ilangpack" || pkg == "offers") && p == "net/http" {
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
				t.Errorf("%s: forbidden http.DefaultClient (use sysutil.SafeHTTPClientForNetwork or explicit timeout client)", relPath)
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

// TestArchVerifyCoreImportGraphFrozen locks the import graph of the standalone offline verifier
// (`internal/verifycore`) and its local formal packages so SQLite, wallet, MCP, or HTTP
// dependencies cannot enter the pure verification path.
func TestArchVerifyCoreImportGraphFrozen(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./internal/verifycore")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./internal/verifycore: %v\n%s", err, string(out))
	}

	allowedOwn := map[string]bool{
		"github.com/kryptokrates/nektar/internal/policy":     true,
		"github.com/kryptokrates/nektar/internal/reasoning":  true,
		"github.com/kryptokrates/nektar/internal/render":     true,
		"github.com/kryptokrates/nektar/internal/verifycore": true,
		"github.com/kryptokrates/nektar-core/abox":           true,
		"github.com/kryptokrates/nektar-core/archive":        true,
		"github.com/kryptokrates/nektar-core/artifactsig":    true,
		"github.com/kryptokrates/nektar-core/buildinfo":      true,
		"github.com/kryptokrates/nektar-core/contracts":      true,
		"github.com/kryptokrates/nektar-core/core":           true,
		"github.com/kryptokrates/nektar-core/guard":          true,
		"github.com/kryptokrates/nektar-core/lattice":        true,
		"github.com/kryptokrates/nektar-core/merkle":         true,
		"github.com/kryptokrates/nektar-core/protocol":       true,
		"github.com/kryptokrates/nektar-core/receipt":        true,
		"github.com/kryptokrates/nektar-core/sqliteutil":     true, // pulled transitively via bstack <- lattice/clearance_transport.go
		"github.com/kryptokrates/nektar-core/sysutil":        true, // pulled transitively via bstack <- lattice/clearance_transport.go
		"github.com/kryptokrates/nektar-core/bstack":         true, // pulled transitively via nektar-core/lattice/clearance_transport.go
	}
	forbiddenTransitive := []string{
		"modernc.org/sqlite",
		"text/template",
		"html/template",
		"os/exec",
		"github.com/lightwebinc/bdns",
		"github.com/modelcontextprotocol/go-sdk",
		"github.com/kryptokrates/nektar-memory",
		"github.com/consensys/gnark",
		"github.com/cedar-policy/cedar-go",
		"github.com/tetratelabs/wazero",
	}

	deps := strings.Fields(string(out))
	const maxTransitivePackages = 370 // +5 internal leaf packages from core split (net -3 external deps)
	if len(deps) > maxTransitivePackages {
		t.Errorf("internal/verifycore transitive package count grew to %d (max %d) — audit newly linked imports before raising ceiling", len(deps), maxTransitivePackages)
	}
	for _, dep := range deps {
		if strings.HasPrefix(dep, "github.com/kryptokrates/nektar/") || strings.HasPrefix(dep, "github.com/kryptokrates/nektar-core/") {
			if !allowedOwn[dep] {
				t.Errorf("internal/verifycore imported unapproved internal package %q — keep offline verifier import graph frozen", dep)
			}
		}
		for _, bad := range forbiddenTransitive {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("internal/verifycore pulled forbidden dependency %q", dep)
			}
		}
	}

	// Direct-import purity across L0-L2 formal packages (no HTTP, SQL, exec, wallet, or bstack).
	directBanned := []string{"net/http", "database/sql", "os/exec", "github.com/kryptokrates/nektar-core/bstack", "github.com/bsv-blockchain/go-sdk/wallet"}
	for _, pkg := range []string{"./internal/policy", "./internal/reasoning", "./internal/render", "./internal/verifycore"} {
		dOut, dErr := exec.Command("go", "list", "-f", "{{range .Imports}}{{.}} {{end}}", pkg).CombinedOutput()
		if dErr != nil {
			t.Fatalf("go list imports %s: %v\n%s", pkg, dErr, string(dOut))
		}
		for imp := range strings.FieldsSeq(string(dOut)) {
			for _, bad := range directBanned {
				if imp == bad || strings.HasPrefix(imp, bad+"/") {
					t.Errorf("%s directly imports forbidden package %q", pkg, imp)
				}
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
	legacyFileLineCeilings := map[string]int{}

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

// TestArchNoOffThesisPackagesReintroduced mechanically enforces docs/specs/00-product-thesis.md §6:
// retired off-thesis crypto-banking packages (internal/{vault,spendpolicy,capmanifest,automaton})
// have been deleted and must never be reintroduced without explicit founder sign-off.
func TestArchNoOffThesisPackagesReintroduced(t *testing.T) {
	retiredOffThesis := []string{"vault", "spendpolicy", "capmanifest", "automaton"}
	for _, pkg := range retiredOffThesis {
		dir := filepath.Join("internal", pkg)
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
			t.Errorf("retired off-thesis package %s contains %d entries — must stay deleted per docs/specs/00-product-thesis.md §6", dir, len(entries))
		}
	}
}

// TestArchPackageSizeRatchet prevents lateral God-package sprawl (where agents split files under 750 LOC
// while piling 20,000+ LOC of shared mutable state into one package, exceeding the 40% context cliff).
func TestArchPackageSizeRatchet(t *testing.T) {
	const defaultMaxPkgProdLines = 5500
	legacyPkgCeilings := map[string]int{
		"cmd/nektar":      19800,
		"internal/server": 17900,
		"internal/judge":  17500,
	}

	got := make(map[string]int)
	walkProdGoFiles(t, []string{"internal", "cmd", "pkg"}, func(relPath string, _ *ast.File) {
		pkgDir := filepath.ToSlash(filepath.Dir(relPath))
		raw, err := os.ReadFile(relPath)
		if err != nil {
			t.Errorf("read %s: %v", relPath, err)
			return
		}
		lines := bytes.Count(raw, []byte("\n"))
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			lines++
		}
		got[pkgDir] += lines
	})

	for pkgDir, lines := range got {
		if ceiling, pinned := legacyPkgCeilings[pkgDir]; pinned {
			if lines > ceiling {
				t.Errorf("%s: package grew to %d prod LOC (exceeds anti-calcification ceiling %d LOC) — extract focused subpackage or delete dead surface", pkgDir, lines, ceiling)
			}
			if lines <= defaultMaxPkgProdLines {
				t.Errorf("%s: shrunk to %d prod LOC (<= %d); remove from legacyPkgCeilings to tighten ratchet", pkgDir, lines, defaultMaxPkgProdLines)
			}
			continue
		}
		if lines > defaultMaxPkgProdLines {
			t.Errorf("%s: package grew to %d prod LOC (exceeds default package cap %d LOC); carve clean subpackage boundary", pkgDir, lines, defaultMaxPkgProdLines)
		}
	}
	for pkgDir := range legacyPkgCeilings {
		if _, ok := got[pkgDir]; !ok {
			t.Errorf("%s: stale entry in legacyPkgCeilings; delete it", pkgDir)
		}
	}
}

// TestArchDefaultCLIHeadlineWedgeFrozen ensures `nektar --help` (`defaultCLICommands` in cmd/nektar/main.go)
// stays boiled down to plain-English Memory & Rules workflows and never leaks frozen off-thesis
// (`vault`, `automaton`) or raw operator/BSV plumbing commands into the outsider headline UX.
func TestArchDefaultCLIHeadlineWedgeFrozen(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "cmd/nektar/main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse cmd/nektar/main.go: %v", err)
	}
	forbiddenInDefaultHelp := map[string]bool{
		"vault": true, "automaton": true, "wallet": true, "store": true,
		"hub": true, "ops": true, "handle": true, "assert": true,
		"rule": true, "policy": true, "adjudicate": true, "serve": true,
	}
	var cmds []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) == 0 || vs.Names[0].Name != "defaultCLICommands" || len(vs.Values) == 0 {
				continue
			}
			cl, ok := vs.Values[0].(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, elt := range cl.Elts {
				bl, ok := elt.(*ast.BasicLit)
				if ok && bl.Kind == token.STRING {
					cmds = append(cmds, strings.Trim(bl.Value, `"`))
				}
			}
		}
	}
	if len(cmds) == 0 {
		t.Fatal("defaultCLICommands not found in cmd/nektar/main.go")
	}
	if len(cmds) > 18 {
		t.Errorf("defaultCLICommands grew to %d commands (max 18) — keep `nektar --help` boiled down and place advanced commands under `--help-all`", len(cmds))
	}
	for _, c := range cmds {
		if forbiddenInDefaultHelp[c] {
			t.Errorf("defaultCLICommands contains off-headline/frozen command %q — keep out of default `nektar --help` per 00-product-thesis.md §6", c)
		}
	}
}

// TestArchAllowedDependencies enforces a strict dependency-cruiser-style package import allowlist
// across internal/* packages so horizontal same-layer tangles cannot silently form.
func TestArchAllowedDependencies(t *testing.T) {
	allowed := map[string]map[string]bool{
		"shellcanon":   {},
		"ipcutil":      {},
		"promscrape":   {},
		"glasswall":    {"reasoning": true, "shellcanon": true},
		"reasoning":    {},
		"policy":       {"reasoning": true},
		"render":       {"reasoning": true},
		"ilangpack":    {"policy": true, "reasoning": true, "render": true, "shellcanon": true},
		"verifycore":   {"policy": true, "reasoning": true, "render": true},
		"offers":       {"reasoning": true, "verifycore": true},
		"evalsuite":    {},
		"judge":        {"glasswall": true, "ilangpack": true, "offers": true, "policy": true, "reasoning": true, "render": true, "shellcanon": true, "verifycore": true},
		"verdictstore": {"ilangpack": true, "judge": true},
		"authornlp":    {"ilangpack": true},
		"server":       {"authornlp": true, "glasswall": true, "ilangpack": true, "ipcutil": true, "judge": true, "policy": true, "promscrape": true, "reasoning": true, "render": true, "verdictstore": true, "verifycore": true},
		"cli":          {"glasswall": true, "reasoning": true},
		"e2e":          {"ilangpack": true, "judge": true, "offers": true, "policy": true, "reasoning": true, "render": true, "server": true, "shellcanon": true, "verdictstore": true, "verifycore": true},
	}

	walkProdGoFiles(t, []string{"internal"}, func(relPath string, f *ast.File) {
		src := internalPkgName(relPath)
		allowSet, ok := allowed[src]
		if !ok {
			t.Errorf("%s: internal/%s missing from TestArchAllowedDependencies allowlist", relPath, src)
			return
		}
		for _, imp := range f.Imports {
			dst, isInternal := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), moduleInternalPrefix)
			if !isInternal {
				continue
			}
			dst, _, _ = strings.Cut(dst, "/")
			if dst == src {
				continue
			}
			if !allowSet[dst] {
				t.Errorf("%s: forbidden horizontal/spaghetti import internal/%s -> internal/%s (not in TestArchAllowedDependencies allowlist)", relPath, src, dst)
			}
		}
	})
}

// TestArchFileFanOutAndNoInitSpaghetti prevents single files from becoming high-fan-out spaghetti hubs
// and forbids hidden package-level func init() side effects.
func TestArchFileFanOutAndNoInitSpaghetti(t *testing.T) {
	const maxInternalImportsPerFile = 6
	walkProdGoFiles(t, []string{"internal", "cmd"}, func(relPath string, f *ast.File) {
		seen := make(map[string]bool)
		for _, imp := range f.Imports {
			dst, ok := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), moduleInternalPrefix)
			if !ok {
				continue
			}
			dst, _, _ = strings.Cut(dst, "/")
			seen[dst] = true
		}
		if len(seen) > maxInternalImportsPerFile {
			t.Errorf("%s: imports %d internal packages (max %d) — split orchestration to avoid spaghetti coupling", relPath, len(seen), maxInternalImportsPerFile)
		}
		for _, decl := range f.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "init" {
				t.Errorf("%s: forbidden hidden func init() side effect — use explicit initialization instead", relPath)
			}
		}
	})
}
