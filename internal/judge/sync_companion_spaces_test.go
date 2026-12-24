package judge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/p2pgasp"
)

type fakeCompanionSpaceServer struct {
	mu                 sync.Mutex
	heads              map[string]string
	capsules           map[string][]byte
	lastExportLocked   bool
	lastImportLocked   bool
	quarantineOnImport string
}

func newFakeCompanionSpaceServer(t *testing.T, token string) (*fakeCompanionSpaceServer, *httptest.Server) {
	t.Helper()
	fc := &fakeCompanionSpaceServer{
		heads:    make(map[string]string),
		capsules: make(map[string][]byte),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && strings.TrimSpace(r.Header.Get("Authorization")) != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		fc.mu.Lock()
		defer fc.mu.Unlock()
		switch r.URL.Path {
		case "/v1/sync/spaces":
			var list []companionSpaceHead
			for sp, hd := range fc.heads {
				list = append(list, companionSpaceHead{Space: sp, HeadCommit: hd})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "spaces": list})
		case "/v1/sync/export":
			var req struct {
				Space              string `json:"space"`
				SinceCommit        string `json:"sinceCommit"`
				IncludeLockedVault bool   `json:"includeLockedVault"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			fc.lastExportLocked = req.IncludeLockedVault
			hd := fc.heads[req.Space]
			raw := fc.capsules[req.Space]
			maxLvl := 79
			if req.IncludeLockedVault {
				maxLvl = 100
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"payload": companionExportPayload{
					Space:       req.Space,
					BaseCommit:  req.SinceCommit,
					HeadCommit:  hd,
					CommitCount: 1,
					MaxLevel:    maxLvl,
					CapsuleB64:  base64.StdEncoding.EncodeToString(raw),
				},
			})
		case "/v1/sync/import":
			var req struct {
				Space              string `json:"space"`
				CapsuleB64         string `json:"capsuleB64"`
				IncludeLockedVault bool   `json:"includeLockedVault"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			fc.lastImportLocked = req.IncludeLockedVault
			raw, _ := base64.StdEncoding.DecodeString(req.CapsuleB64)
			if fc.quarantineOnImport != "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":         true,
					"headCommit": fc.heads[req.Space],
					"result": map[string]any{
						"importedCommits":   1,
						"importedFragments": 1,
						"quarantineBranch":  fc.quarantineOnImport,
					},
				})
				return
			}
			newHead := "synced-" + string(raw)
			fc.heads[req.Space] = newHead
			fc.capsules[req.Space] = raw
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":         true,
				"headCommit": newHead,
				"result": map[string]any{
					"importedCommits":   1,
					"importedFragments": 2,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return fc, srv
}

func TestSyncWorkerBridgesCompanionSpacesAndLockedVaultFlagOverP2P(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	hubNode, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer hubNode.Close()
	hubTS := httptest.NewServer(hubNode.Handler())
	defer hubTS.Close()

	svcA, _ := newTestMemoryService(t)
	svcB, _ := newTestMemoryService(t)

	compA, srvA := newFakeCompanionSpaceServer(t, "tok-a")
	compB, srvB := newFakeCompanionSpaceServer(t, "tok-b")
	compA.heads["daily-notes"] = "head-a1"
	compA.capsules["daily-notes"] = []byte("public-and-working-notes-v1")

	swA := NewSyncWorker(svcA, func() []string { return []string{hubTS.URL} }, nil)
	defer swA.Stop()
	swA.SetCompanionEndpoint(srvA.URL, "tok-a")
	swA.SetP2PConfig(p2pgasp.MeshConfig{ListenAddr: "127.0.0.1:0", DisableLAN: true, DisablePortMap: true, DisableRoamWatch: true})

	swB := NewSyncWorker(svcB, func() []string { return []string{hubTS.URL} }, nil)
	defer swB.Stop()
	swB.SetCompanionEndpoint(srvB.URL, "tok-b")
	swB.SetP2PConfig(p2pgasp.MeshConfig{ListenAddr: "127.0.0.1:0", DisableLAN: true, DisablePortMap: true, DisableRoamWatch: true})

	tok, _, err := swA.Pair(ctx, "laptop-a", []string{hubTS.URL}, bstack.SyncTransportAuto, 10*time.Minute)
	if err != nil {
		t.Fatalf("swA.Pair: %v", err)
	}
	if _, err := swB.Join(ctx, tok, "desktop-b"); err != nil {
		t.Fatalf("swB.Join: %v", err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		compB.mu.Lock()
		got := string(compB.capsules["daily-notes"])
		compB.mu.Unlock()
		if got == "public-and-working-notes-v1" {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	compB.mu.Lock()
	gotCap := string(compB.capsules["daily-notes"])
	impLocked := compB.lastImportLocked
	compB.mu.Unlock()
	if gotCap != "public-and-working-notes-v1" {
		t.Fatalf("expected companion Space daily-notes to converge on Device B, got %q", gotCap)
	}
	if impLocked {
		t.Fatal("expected IncludeLockedVault=false by default on Device B")
	}

	// Verify QuarantineBranch conflict from companion is surfaced in SyncWorker.Status().Conflicts!
	compB.mu.Lock()
	compB.quarantineOnImport = "conflict/daily-notes-offline"
	compB.mu.Unlock()
	compA.mu.Lock()
	compA.heads["daily-notes"] = "head-a2-conflict"
	compA.capsules["daily-notes"] = []byte("conflicting-edit-v2")
	compA.mu.Unlock()

	if _, err := swA.SyncNow(ctx); err != nil {
		t.Fatalf("swA.SyncNow: %v", err)
	}
	dl2 := time.Now().Add(5 * time.Second)
	for time.Now().Before(dl2) {
		if len(swB.Status().Conflicts) > 0 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	confs := swB.Status().Conflicts
	if len(confs) == 0 || confs[0].QuarantineBranch != "conflict/daily-notes-offline" {
		t.Fatalf("expected companion quarantine conflict in swB.Status().Conflicts, got %+v", confs)
	}
}
