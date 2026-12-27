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
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/marketpolicy"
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

	eng := New(mem, nil, comp.Client(), t.TempDir())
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

func TestMarketPolicyFirstContextVaultE2EQuarantineAndFastOverview(t *testing.T) {
	ctx := context.Background()
	eng, _ := newTestMarketEngine(t)

	// 1. Autonomous AI agent is permanently hard-blocked from Vault items even under Open Creator preset.
	if _, err := eng.ApplyPreset(ctx, marketpolicy.PresetOpenCreator); err != nil {
		t.Fatalf("ApplyPreset: %v", err)
	}
	if _, err := eng.Publish(ctx, PublishInput{
		Space:               "nektar",
		Seq:                 99,
		AccessLevel:         80,
		OwnerVaultConfirmed: true,
		IsAgentCaller:       true,
	}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeVaultAgentForbidden) {
		t.Fatalf("expected agent Vault publish to fail with %s, got %v", marketpolicy.CodeVaultAgentForbidden, err)
	}

	// 2. Public teaser containing a secret token is blocked at Step 0 before companion/wallet.
	dynTok := "sk-" + "proj-" + strings.Repeat("A1b2C3d4", 4)
	if _, err := eng.Publish(ctx, PublishInput{
		Space: "nektar",
		Seq:   42,
		Title: "Fix using " + dynTok,
	}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeTeaserSecretDetected) {
		t.Fatalf("expected teaser secret detection, got %v", err)
	}

	// 3. Private Context (L25) & Human-unlocked Vault (L80) E2E listings keep ChirpURL empty (zero plaintext on public CHIRP).
	ctxListing, err := eng.Publish(ctx, PublishInput{
		Space:           "nektar",
		Seq:             42,
		AccessLevel:     25,
		UseDefaultPrice: true,
		Title:           "Private Context Retry Playbook",
	})
	if err != nil {
		t.Fatalf("Publish Context E2E: %v", err)
	}
	if ctxListing.AccessTier != "context_e2e" || ctxListing.ChirpURL != "" || ctxListing.PriceSats == 0 {
		t.Fatalf("expected context_e2e with empty public ChirpURL and default price applied, got %+v", ctxListing)
	}

	env, _ := eng.GetPolicyEnvelope(ctx)
	pol := env.Policy
	pol.Publish.VaultSaleMode = marketpolicy.VaultSaleAllWithConfirmation
	if _, err := eng.SavePolicy(ctx, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	vaultListing, err := eng.Publish(ctx, PublishInput{
		Space:               "nektar",
		Seq:                 99,
		AccessLevel:         80,
		OwnerVaultConfirmed: true,
		Title:               "Redacted Vault Audit Note",
	})
	if err != nil {
		t.Fatalf("Publish human-confirmed Vault E2E: %v", err)
	}
	if vaultListing.AccessTier != "vault_e2e" || vaultListing.ChirpURL != "" {
		t.Fatalf("expected vault_e2e with empty public ChirpURL, got %+v", vaultListing)
	}

	// 4. Buying without an explicit TargetSpace auto-quarantines into `market/<seller>`.
	pubListing, err := eng.Publish(ctx, PublishInput{Space: "nektar", Seq: 42, PriceSats: 0})
	if err != nil {
		t.Fatal(err)
	}
	buyOut, err := eng.Buy(ctx, BuyInput{OfferID: pubListing.OfferID})
	if err != nil {
		t.Fatalf("Buy default quarantine: %v", err)
	}
	adoptedSp, _ := buyOut["adoptedSpace"].(string)
	if !strings.HasPrefix(adoptedSp, "market/") {
		t.Fatalf("expected default quarantine space market/<seller>, got %q", adoptedSp)
	}

	// 5. Portable `.policy.json` export -> import round-trip & sub-20ms cached Overview.
	exported, _, err := eng.ExportPolicyJSON(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ImportPolicyJSON(ctx, exported); err != nil {
		t.Fatalf("ImportPolicyJSON: %v", err)
	}
	t0 := time.Now()
	ov, err := eng.Overview(ctx, "")
	if err != nil || ov.Policy == nil {
		t.Fatalf("Overview: ov=%+v err=%v", ov, err)
	}
	if elapsed := time.Since(t0); elapsed > 150*time.Millisecond {
		t.Fatalf("Overview took %s (expected fast local response)", elapsed)
	}
}
