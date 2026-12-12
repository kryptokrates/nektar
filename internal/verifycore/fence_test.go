package verifycore

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestVerifycoreWASMImportFence keeps the browser verifier (GOOS=js) free of heavyweight or
// custody-bearing packages. verifycore must never link SQLite, the store/memory/wallet/chain/server
// layers, the MCP SDK, or wazero.
//
// net/http is NOT fenced: it is pulled in transitively by github.com/bsv-blockchain/go-sdk
// (chaintracker, whatsonchain) and lightwebinc/bcommon, which provide the SPV / Merkle primitives the
// verifier needs. The WASM payload is instead bounded by the CI size budget.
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
		"github.com/tetratelabs/wazero",
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, bad := range forbidden {
			if dep == bad || strings.HasPrefix(dep, bad+"/") {
				t.Errorf("verifycore (js/wasm) must not depend on %s", dep)
			}
		}
	}
}
