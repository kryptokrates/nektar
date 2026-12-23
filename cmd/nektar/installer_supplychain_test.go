package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func buildSingleFileZip(t *testing.T, entryName string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(entryName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestInstallerSupplyChain_POSIXSyntaxAndCompanionSHA256FailClosed verifies Checklist #6 (OpenSSF Supply Chain):
//  1. install/install.sh parses cleanly as strict POSIX shell (`mvdan.cc/sh/v3/syntax` LangPOSIX) and enforces SHA256SUMS on BOTH nektar and nektar-memory.
//  2. install/install.ps1 enforces pure 7-bit ASCII and fails closed when nektar-memory's archive differs by 1 byte from SHA256SUMS,
//     then succeeds into a clean virgin install dir when SHA256SUMS matches.
func TestInstallerSupplyChain_POSIXSyntaxAndCompanionSHA256FailClosed(t *testing.T) {
	shPath := filepath.Join("..", "..", "install", "install.sh")
	psPath := filepath.Join("..", "..", "install", "install.ps1")

	shRaw, err := os.ReadFile(shPath)
	if err != nil {
		t.Fatalf("read %s: %v", shPath, err)
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangPOSIX))
	if _, pErr := parser.Parse(bytes.NewReader(shRaw), "install.sh"); pErr != nil {
		t.Fatalf("install.sh failed strict POSIX syntax parse: %v", pErr)
	}
	shStr := string(shRaw)
	for _, must := range []string{"nektar-memory-SHA256SUMS", "nektar-tui-SHA256SUMS", "refusing unverified companion binary", "NEKTAR_MEMORY_RELEASE_BASE_URL", "NEKTAR_TUI_RELEASE_BASE_URL"} {
		if !strings.Contains(shStr, must) {
			t.Fatalf("install.sh missing companion SHA256SUMS guard %q", must)
		}
	}

	psRaw, err := os.ReadFile(psPath)
	if err != nil {
		t.Fatalf("read %s: %v", psPath, err)
	}
	for i, b := range psRaw {
		if b > 0x7f {
			t.Fatalf("install.ps1 must remain pure 7-bit ASCII for Windows PowerShell 5.1 (non-ASCII byte 0x%02x at offset %d)", b, i)
		}
	}
	psStr := string(psRaw)
	for _, must := range []string{"nektar-memory-SHA256SUMS", "nektar-tui-SHA256SUMS", "refusing unverified companion binary", "NEKTAR_MEMORY_RELEASE_BASE_URL", "NEKTAR_TUI_RELEASE_BASE_URL"} {
		if !strings.Contains(psStr, must) {
			t.Fatalf("install.ps1 missing companion SHA256SUMS guard %q", must)
		}
	}

	if runtime.GOOS != "windows" {
		return
	}
	pwshBin, lookErr := exec.LookPath("powershell.exe")
	if lookErr != nil {
		t.Skip("powershell.exe not available")
	}

	nektarZip := buildSingleFileZip(t, "nektar.exe", []byte("MZ-synthetic-nektar-bin"))
	nektarSum := sha256.Sum256(nektarZip)
	nektarSumsTxt := fmt.Sprintf("%s  nektar-windows-amd64.zip\n", hex.EncodeToString(nektarSum[:]))

	memZipClean := buildSingleFileZip(t, "nektar-memory.exe", []byte("MZ-synthetic-nektar-memory-bin"))
	memSum := sha256.Sum256(memZipClean)
	memSumsTxt := fmt.Sprintf("%s  nektar-memory-windows-amd64.zip\n", hex.EncodeToString(memSum[:]))

	tuiZipClean := buildSingleFileZip(t, "nektar-tui.exe", []byte("MZ-synthetic-nektar-tui-bin"))
	tuiSum := sha256.Sum256(tuiZipClean)
	tuiSumsTxt := fmt.Sprintf("%s  nektar-tui-windows-amd64.zip\n", hex.EncodeToString(tuiSum[:]))

	var tamperCompanion atomic.Bool
	tamperCompanion.Store(true)

	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nektar/nektar-windows-amd64.zip":
			_, _ = w.Write(nektarZip)
		case "/nektar/SHA256SUMS":
			_, _ = w.Write([]byte(nektarSumsTxt))
		case "/nektar/SHA256SUMS.ed25519":
			http.NotFound(w, r)
		case "/memory/nektar-memory-windows-amd64.zip":
			payload := append([]byte(nil), memZipClean...)
			if tamperCompanion.Load() {
				payload[len(payload)-4] ^= 0xff // flip 1 byte in companion ZIP!
			}
			_, _ = w.Write(payload)
		case "/memory/SHA256SUMS":
			_, _ = w.Write([]byte(memSumsTxt))
		case "/tui/nektar-tui-windows-amd64.zip":
			_, _ = w.Write(tuiZipClean)
		case "/tui/SHA256SUMS":
			_, _ = w.Write([]byte(tuiSumsTxt))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirror.Close()

	absPS, err := filepath.Abs(psPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Tampered nektar-memory archive -> MUST FAIL CLOSED and NOT write nektar-memory.exe!
	badInstallDir := filepath.Join(t.TempDir(), "bad-install")
	badHome := filepath.Join(t.TempDir(), "bad-home")
	cmdBad := exec.CommandContext(context.Background(), pwshBin, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", absPS, "-NoUp", "-NoSetup", "-NoService") //nolint:gosec // controlled test execution of repo install.ps1
	cmdBad.Env = append(os.Environ(),
		"NEKTAR_BIN_DIR="+badInstallDir,
		"NEKTAR_NO_PATH_MODIFY=1",
		"NEKTAR_RELEASE_BASE_URL="+mirror.URL+"/nektar",
		"NEKTAR_MEMORY_RELEASE_BASE_URL="+mirror.URL+"/memory",
		"NEKTAR_TUI_RELEASE_BASE_URL="+mirror.URL+"/tui",
		"NEKTAR_REQUIRE_RELEASE_SIG=0",
		"USERPROFILE="+badHome,
		"HOME="+badHome,
	)
	outBad, errBad := cmdBad.CombinedOutput()
	if errBad == nil {
		t.Fatalf("SECURITY FAILURE: install.ps1 succeeded despite 1-byte tampered nektar-memory.zip!\nout=%s", string(outBad))
	}
	if !strings.Contains(string(outBad), "SHA-256 mismatch for nektar-memory-windows-amd64.zip") {
		t.Fatalf("expected SHA-256 mismatch error for nektar-memory, got err=%v out=%s", errBad, string(outBad))
	}
	if _, statErr := os.Stat(filepath.Join(badInstallDir, "nektar-memory.exe")); statErr == nil {
		t.Fatalf("SECURITY FAILURE: tampered nektar-memory.exe was written to disk!")
	}

	// 2. Clean untampered release -> installs BOTH verified binaries cleanly!
	tamperCompanion.Store(false)
	okInstallDir := filepath.Join(t.TempDir(), "ok-install")
	okHome := filepath.Join(t.TempDir(), "ok-home")
	cmdOK := exec.CommandContext(context.Background(), pwshBin, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", absPS, "-NoUp", "-NoSetup", "-NoService") //nolint:gosec // controlled test execution of repo install.ps1
	cmdOK.Env = append(os.Environ(),
		"NEKTAR_BIN_DIR="+okInstallDir,
		"NEKTAR_NO_PATH_MODIFY=1",
		"NEKTAR_RELEASE_BASE_URL="+mirror.URL+"/nektar",
		"NEKTAR_MEMORY_RELEASE_BASE_URL="+mirror.URL+"/memory",
		"NEKTAR_TUI_RELEASE_BASE_URL="+mirror.URL+"/tui",
		"NEKTAR_REQUIRE_RELEASE_SIG=0",
		"USERPROFILE="+okHome,
		"HOME="+okHome,
	)
	outOK, errOK := cmdOK.CombinedOutput()
	if errOK != nil {
		t.Fatalf("expected clean verified install.ps1 to succeed, got err=%v\nout=%s", errOK, string(outOK))
	}
	for _, binName := range []string{"nektar.exe", "nektar-memory.exe", "nektar-tui.exe"} {
		if _, statErr := os.Stat(filepath.Join(okInstallDir, binName)); statErr != nil {
			t.Fatalf("expected %s installed in %s: %v", binName, okInstallDir, statErr)
		}
	}
}
