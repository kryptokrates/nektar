package verifycore

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestVerifycoreWASMImportFence keeps the browser verifier (GOOS=js) free of heavyweight or
// custody-bearing packages. verifycore must never link SQLite, the store/memory/wallet/chain/server
// layers, the MCP SDK, agenthooks, goredact, or wazero. In the default nektar_lite build, it also
// bans Mangle/ANTLR4, klauspost/compress (Zstd), go-sdk/wallet, and stretchr/testify.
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
		"github.com/kryptokrates/nektar/internal/hooks",
		"github.com/modelcontextprotocol/go-sdk",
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
		"codeberg.org/TauCeti/mangle-go",
		"github.com/antlr4-go/antlr",
		"github.com/klauspost/compress",
		"github.com/bsv-blockchain/go-sdk/wallet",
		"github.com/stretchr/testify",
		"go.yaml.in/yaml",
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
