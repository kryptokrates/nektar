package verifycore

import (
	"os/exec"
	"strings"
	"testing"
)

// TestVerifycoreImportFence keeps the standalone offline verifier free of heavyweight or
// custody-bearing packages. verifycore runs the single canonical Google Mangle engine
// (codeberg.org/TauCeti/mangle-go) across CLI and server while banning SQLite,
// store/judge/wallet/chain/server, MCP SDK, prose NLP, agenthooks, goredact, and wazero.
func TestVerifycoreImportFence(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns `go list`; run without -short")
	}
	cmd := exec.Command("go", "list", "-deps", "./")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list failed: %v\n%s", err, out)
	}
	forbidden := []string{
		"modernc.org/sqlite",
		"github.com/kryptokrates/nektar-core/store",
		"github.com/kryptokrates/nektar-core/spendguard",
		"github.com/kryptokrates/nektar/internal/judge",
		"github.com/kryptokrates/nektar-core/wallet",
		"github.com/kryptokrates/nektar-core/chain",
		"github.com/kryptokrates/nektar/internal/server",
		"github.com/modelcontextprotocol/go-sdk",
		"github.com/tsawler/prose",
		"github.com/speakeasy-api/agenthooks",
		"github.com/baum-ai/goredact",
		"github.com/tetratelabs/wazero",
	}
	for dep := range strings.FieldsSeq(string(out)) {
		for _, bad := range forbidden {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("verifycore must not depend on %s", dep)
			}
		}
	}
	directOut, err := exec.Command("go", "list", "-f", "{{range .Imports}}{{.}} {{end}}", "./").CombinedOutput()
	if err != nil {
		t.Fatalf("go list direct imports failed: %v\n%s", err, directOut)
	}
	for _, bad := range []string{"net/http", "database/sql", "os/exec", "github.com/bsv-blockchain/go-sdk/wallet", "github.com/stretchr/testify"} {
		for imp := range strings.FieldsSeq(string(directOut)) {
			if imp == bad || strings.HasPrefix(imp, bad+"/") {
				t.Errorf("verifycore must not directly import %s", imp)
			}
		}
	}
}
