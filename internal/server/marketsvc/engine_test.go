package marketsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func newTestMarketEngine(t *testing.T) (*Engine, *judge.Service) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}

	comp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/share":
			var req struct {
				Space  string `json:"space"`
				Seq    int64  `json:"seq"`
				Title  string `json:"title"`
				DryRun bool   `json:"dryRun"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.Contains(strings.ToLower(req.Title), "[!lock]") {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"Vault block forbidden"}`))
				return
			}
			pkt := base64.StdEncoding.EncodeToString([]byte(`{"schema":"nektar-memory-packet/v1","space":"` + req.Space + `"}`))
			if req.DryRun {
				pkt = ""
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                true,
				"sourceSpace":       req.Space,
				"sourceSeq":         max(req.Seq, 42),
				"title":             firstNonEmpty(req.Title, "Pass NEKTAR_NO_MEMORY=1 on Windows E2E"),
				"qualityTier":       "verify_pass",
				"sanitizedMarkdown": "Pass NEKTAR_NO_MEMORY=1 so companion_autostart never locks TempDir.",
				"packetBase64":      pkt,
				"shared":            []map[string]any{{"kind": "fix", "label": "nektar#42 Windows E2E lock fix"}},
				"keptPrivate":       []map[string]any{{"kind": "locked_callout", "label": "1 [!LOCK] Vault secret stayed on device"}},
			})
		case r.URL.Path == "/v1/adopt":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "imported": 1})
		case r.URL.Path == "/v1/recall":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{"space": "nektar", "seq": 42, "title": "Pass NEKTAR_NO_MEMORY=1 on Windows E2E", "class": "fix", "level": 25, "zone": "context"},
					{"space": "nektar", "seq": 99, "title": "Vault credential", "class": "secret", "level": 80, "zone": "vault"},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "notes": []any{}})
		}
	}))
	t.Cleanup(comp.Close)

	disc := discovery.New(nil, nil, comp.Client())
	eng := New(mem, disc, comp.Client(), t.TempDir())
	eng.SetCompanionURL(comp.URL)
	return eng, mem
}

func TestMarketEnginePublishBuyBountyReclaimRetractAndLoom(t *testing.T) {
	ctx := context.Background()
	eng, mem := newTestMarketEngine(t)

	// 1. Dry-run preview returns Shared vs. KeptPrivate without mutating state.
	preview, err := eng.Publish(ctx, PublishInput{
		Space:     "nektar",
		Seq:       42,
		PriceSats: 0,
		DryRun:    true,
	})
	if err != nil {
		t.Fatalf("Publish dryRun: %v", err)
	}
	if len(preview.Shared) != 1 || len(preview.KeptPrivate) != 1 || len(preview.Fragments) != 1 || preview.Fragments[0].Ref != "nektar#42" {
		t.Fatalf("unexpected dryRun preview: %+v", preview)
	}
	ov0, err := eng.Overview(ctx, "")
	if err != nil || len(ov0.Published) != 0 {
		t.Fatalf("expected 0 persisted listings after dryRun, got %+v err=%v", ov0, err)
	}

	// 2. Live publish of free 0-sat fragment bundle + free Buy/Adopt + Honey Loom threads.
	liveRec, err := eng.Publish(ctx, PublishInput{
		Space:     "nektar",
		Seq:       42,
		PriceSats: 0,
		Domains:   []string{"golang"},
	})
	if err != nil {
		t.Fatalf("Publish live: %v", err)
	}
	if liveRec.ChirpURL == "" {
		t.Fatalf("expected ChirpURL populated on published MemoryPacket, got %+v", liveRec)
	}
	buyRes, err := eng.Buy(ctx, BuyInput{OfferID: liveRec.OfferID, TargetSpace: "team-go"})
	if err != nil {
		t.Fatalf("Buy 0-sat listing: %v", err)
	}
	if buyRes["adopted"] != true {
		t.Fatalf("expected auto-adopt=true on CHIRP MemoryPacket, got %+v", buyRes)
	}

	// 3. Agent SpendGuard enforcement when paid bounty exceeds daily cap!
	mem.Chain().SpendGuard().SetLimits(500, 1000)
	_, err = eng.Bounty(ctx, BountyInput{
		Op:            "post",
		Query:         "Windows SQLite WAL busy_timeout dead-end",
		Sats:          2500,
		IsAgentCaller: true,
	})
	if !errors.Is(err, ErrSpendGuardApprovalRequired) {
		t.Fatalf("expected ErrSpendGuardApprovalRequired when agent exceeds daily cap, got %v", err)
	}

	// 4. Within-cap Wanted bounty post + expired reclaim + L1 kill-switch retract + CSV ledger export.
	bounty, err := eng.Bounty(ctx, BountyInput{
		Op:    "post",
		Query: "Windows E2E TempDir lock fix",
		Sats:  600,
	})
	if err != nil {
		t.Fatalf("Bounty post within cap: %v", err)
	}
	// Force expiry in state to verify Reclaim accounting.
	eng.mu.Lock()
	st := eng.loadStateLocked()
	st.Bounties[0].ExpiresAt = 1
	_ = eng.saveStateLocked(st)
	eng.mu.Unlock()

	recOut, err := eng.Reclaim(ctx, ReclaimInput{ID: bounty.WantID})
	if err != nil || recOut["status"] != "reclaimed" {
		t.Fatalf("Reclaim expired bounty failed: out=%+v err=%v", recOut, err)
	}

	retracted, err := eng.Retract(ctx, liveRec.OfferID)
	if err != nil || retracted.Status != "retracted" {
		t.Fatalf("Retract failed: rec=%+v err=%v", retracted, err)
	}

	ov, err := eng.Overview(ctx, "")
	if err != nil {
		t.Fatalf("Overview: %v", err)
	}
	if len(ov.History) < 4 {
		t.Fatalf("expected >=4 money-flow ledger rows (publish, buy, bounty, reclaim, retract), got %d", len(ov.History))
	}
	csvRaw := ExportHistoryCSV(ov.History)
	if !strings.Contains(csvRaw, "nektar#42") || !strings.Contains(csvRaw, "reclaimed") {
		t.Fatalf("unexpected CSV export:\n%s", csvRaw)
	}
}
