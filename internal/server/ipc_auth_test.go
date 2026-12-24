package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/ipc"
)

func TestIPCPeerAuthMiddleware(t *testing.T) {
	app := &App{cfg: Config{APIToken: "tcp-api-tok", OperatorToken: "tcp-op-tok"}}
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, _ := CallerAuthFromContext(r.Context())
		if !auth.Authenticated || !auth.IsOperator {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux := http.NewServeMux()
	mux.Handle("GET /agent", app.withAuth(okHandler))
	mux.Handle("GET /op", app.withOperatorAuth(okHandler))

	// 1. Without peer identity or bearer token, both fail 401.
	for _, path := range []string{"/agent", "/op"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("TCP %s without token returned %d, want 401", path, rec.Code)
		}
	}

	// 2. Over kernel-verified OS IPC, both succeed without bearer tokens.
	var pol ipc.PeerPolicy
	var ep string
	if runtime.GOOS == "windows" {
		sid, err := ipc.CurrentUserSID()
		if err != nil {
			t.Fatal(err)
		}
		pol.AllowedSIDs = []string{sid}
		ep = fmt.Sprintf(`\\.\pipe\nektar-rules-ipc-test-%d`, time.Now().UnixNano())
	} else {
		ep = t.TempDir() + "/rules.sock"
	}
	ln, err := ipc.Listen(ep, pol)
	if err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewHTTPServer(pol, mux)
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close(); _ = ln.Close() }()

	cli := ipc.DialHTTPClient(ep, 3*time.Second)
	for _, path := range []string{"/agent", "/op"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://nektar-rules"+path, nil)
		resp, dErr := cli.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("IPC %s returned %d, want 200", path, resp.StatusCode)
		}
	}
}
