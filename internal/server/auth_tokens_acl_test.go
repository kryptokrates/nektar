package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/kryptokrates/nektar-core/sysutil"
)

func TestHandleGetZKProofMissingReturns404WithoutPanic(t *testing.T) {
	app, _ := newTestAuthApp(t, Config{})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18420/v1/zkproof/abababababababababababababababababababababababababababababababab", nil)
	req.RemoteAddr = "127.0.0.1:41234"
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown ZK proof commit, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestReadOrCreateTokenFileHardensSecretACL(t *testing.T) {
	dir := t.TempDir()
	tokPath := filepath.Join(dir, "operator-token")

	tok1, created, err := ReadOrCreateTokenFile(tokPath)
	if err != nil {
		t.Fatalf("ReadOrCreateTokenFile create: %v", err)
	}
	if !created || len(tok1) < 32 {
		t.Fatalf("expected newly created >=32-char token, got created=%v len=%d", created, len(tok1))
	}
	if err := sysutil.VerifySecretFileACL(tokPath); err != nil {
		t.Fatalf("newly created token file failed strict ACL check: %v", err)
	}

	tok2, created2, err := ReadOrCreateTokenFile(tokPath)
	if err != nil {
		t.Fatalf("ReadOrCreateTokenFile reload: %v", err)
	}
	if created2 || tok2 != tok1 {
		t.Fatalf("expected identical reloaded token, created=%v match=%v", created2, tok2 == tok1)
	}
	if err := sysutil.VerifySecretFileACL(tokPath); err != nil {
		t.Fatalf("reloaded token file failed strict ACL check: %v", err)
	}
}

func TestHardenDataDirSecretACLsCoversWorkflowsKeyAndDockToken(t *testing.T) {
	dir := t.TempDir()
	wfKey := filepath.Join(dir, "workflows.key")
	dockTok := filepath.Join(dir, "dock-token")
	for _, p := range []string{wfKey, dockTok} {
		if err := os.WriteFile(p, []byte("0123456789abcdef0123456789abcdef\n"), 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", p, err)
		}
	}
	HardenDataDirSecretACLs(dir)
	for _, p := range []string{wfKey, dockTok} {
		if err := sysutil.VerifySecretFileACL(p); err != nil {
			t.Fatalf("expected %s to pass VerifySecretFileACL after HardenDataDirSecretACLs: %v", p, err)
		}
	}
}
