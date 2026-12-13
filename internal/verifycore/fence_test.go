package verifycore

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestVerifycoreWASMImportFence keeps the browser verifier (GOOS=js) free of heavyweight or
// custody-bearing packages. verifycore runs the single canonical Google Mangle engine
// (codeberg.org/TauCeti/mangle-go) across CLI, server, and browser while banning SQLite,
// store/memory/wallet/chain/server, MCP SDK, prose NLP, agenthooks, goredact, Zstd, and wazero.
func TestVerifycoreWASMImportFence(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns `go list`; run without -short")
	}
	cmd := exec.Command("go", "list", "-deps", "./")
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list (js/wasm) failed: %v\n%s", err, out)
	}
	forbidden := []string{
		"modernc.org/sqlite",
		"github.com/kryptokrates/nektar/internal/store",
		"github.com/kryptokrates/nektar/internal/memory",
		"github.com/kryptokrates/nektar/internal/wallet",
		"github.com/kryptokrates/nektar/internal/chain",
		"github.com/kryptokrates/nektar/internal/server",
		"github.com/modelcontextprotocol/go-sdk",
		"github.com/tsawler/prose",
		"github.com/speakeasy-api/agenthooks",
		"github.com/baum-ai/goredact",
		"github.com/tetratelabs/wazero",
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, bad := range forbidden {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("verifycore (js/wasm) must not depend on %s", dep)
			}
		}
	}

	liteCmd := exec.Command("go", "list", "-tags", "nektar_lite", "-deps", "../../cmd/verifywasm")
	liteCmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")
	liteOut, err := liteCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -tags nektar_lite (js/wasm) failed: %v\n%s", err, liteOut)
	}
	forbiddenLite := append(append([]string(nil), forbidden...),
		"github.com/bsv-blockchain/go-sdk/wallet",
		"github.com/stretchr/testify",
		"net/http/httptest",
	)
	for _, dep := range strings.Fields(string(liteOut)) {
		for _, bad := range forbiddenLite {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("cmd/verifywasm -tags nektar_lite (js/wasm) must not depend on %s", dep)
			}
		}
	}
}
