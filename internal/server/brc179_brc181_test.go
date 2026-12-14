package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar/internal/buildinfo"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar/internal/wallet"
)

func TestBRC179_BuildPinEnforcementAndPreAuthGate(t *testing.T) {
	// 0. Assert buildinfo pins match capmanifest pins verbatim.
	if buildinfo.PinnedCapabilityManifestStrictReadOnly != capmanifest.PinnedFingerprintStrictReadOnly ||
		buildinfo.PinnedCapabilityManifestJudge != capmanifest.PinnedFingerprintJudge ||
		buildinfo.PinnedCapabilityManifestOperator != capmanifest.PinnedFingerprintOperator {
		t.Fatal("buildinfo BRC-179 manifest pins diverge from capmanifest constants")
	}

	// 1. Swapped manifest file on disk MUST refuse server.NewApp construction with ErrManifestPinMismatch!
	_, opPub := newEphemeralProtoWallet(t)
	baseApp, _ := newTestAuthApp(t, Config{OperatorPubKey: opPub, ToolProfile: "judge"})
	opManifest, _, err := capmanifest.BuiltinManifestForProfile("operator")
	if err != nil {
		t.Fatal(err)
	}
	swappedPath := filepath.Join(t.TempDir(), "swapped-operator-manifest.json")
	rawSwapped, _ := opManifest.MarshalJSONDocument()
	if err := os.WriteFile(swappedPath, rawSwapped, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewApp(baseApp.mem, Config{
		OperatorPubKey:         opPub,
		ToolProfile:            "judge",
		CapabilityManifestFile: swappedPath,
	}); !errors.Is(err, capmanifest.ErrManifestPinMismatch) {
		t.Fatalf("swapped manifest file MUST refuse NewApp with ErrManifestPinMismatch, got %v", err)
	}

	// 2. Under strict-readonly profile:
	//    - GET /v1/capabilities/manifest and /.well-known/nektar publish the exact pinned fingerprint.
	//    - POST /v1/vaults/any/cosign is rejected with 403 ERR_CAPABILITY_DENIED *BEFORE* BRC-104 auth runs!
	//    - MCP ledger(action=anchor) fails closed with ErrCapabilityDenied while ledger(action=state) passes!
	roApp, _ := newTestAuthApp(t, Config{OperatorPubKey: opPub, ToolProfile: "strict-readonly"})
	roTS := httptest.NewServer(roApp.Handler())
	defer roTS.Close()

	resp, err := roTS.Client().Get(roTS.URL + "/v1/capabilities/manifest")
	if err != nil {
		t.Fatal(err)
	}
	rawMF, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/capabilities/manifest HTTP %d: %s", resp.StatusCode, rawMF)
	}
	parsedMF, err := capmanifest.ParseManifestJSON(rawMF)
	if err != nil || parsedMF.Fingerprint() != capmanifest.PinnedFingerprintStrictReadOnly {
		t.Fatalf("manifest endpoint mismatch: err=%v fp=%s", err, parsedMF.Fingerprint())
	}

	// Unauthenticated POST /v1/vaults/v1/cosign MUST fail at Layer 0 (403 ERR_CAPABILITY_DENIED), NOT 401 auth!
	cResp, err := roTS.Client().Post(roTS.URL+"/v1/vaults/v1/cosign", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	cBody, _ := io.ReadAll(cResp.Body)
	_ = cResp.Body.Close()
	if cResp.StatusCode != http.StatusForbidden || !strings.Contains(string(cBody), "ERR_CAPABILITY_DENIED") {
		t.Fatalf("strict-readonly cosign must fail at BRC-179 gate BEFORE auth (403 ERR_CAPABILITY_DENIED), got %d: %s", cResp.StatusCode, cBody)
	}

	// Under default judge profile, opt-in agent-wallet create-action is ALSO withheld by SPEND default-off!
	judgeTS := httptest.NewServer(baseApp.Handler())
	defer judgeTS.Close()
	awResp, err := judgeTS.Client().Post(judgeTS.URL+"/v1/agent-wallet/create-action", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	awBody, _ := io.ReadAll(awResp.Body)
	_ = awResp.Body.Close()
	if awResp.StatusCode != http.StatusForbidden || !strings.Contains(string(awBody), "ERR_CAPABILITY_DENIED") {
		t.Fatalf("judge profile must withhold opt-in agent-wallet create-action by BRC-179 tier default, got %d: %s", awResp.StatusCode, awBody)
	}

	// MCP ledger(action=anchor) denied under strict-readonly while ledger(action=state) passes.
	if _, err := roApp.toolbox.ExecLedger(context.Background(), MCPLedgerInput{Action: "anchor", Ledger: "default"}); !errors.Is(err, capmanifest.ErrCapabilityDenied) {
		t.Fatalf("strict-readonly ledger(anchor) must fail ErrCapabilityDenied, got %v", err)
	}
	if _, err := roApp.toolbox.ExecLedger(context.Background(), MCPLedgerInput{Action: "state", Ledger: "default"}); err != nil {
		t.Fatalf("strict-readonly ledger(state) should pass: %v", err)
	}
}

func TestBRC181_FusedGate2VaultAndOptInAutonomousCreateAction(t *testing.T) {
	ctx := context.Background()
	opWallet, opPub := newEphemeralProtoWallet(t)
	app, _ := newTestAuthApp(t, Config{
		OperatorPubKey: opPub,
		ToolProfile:    "operator", // enables opt-in agent-wallet/create-action alongside Gate 2 vaults
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	agentIDPath := filepath.Join(t.TempDir(), "brc181-bot.identity.json")
	agentPub, err := wallet.CreateAgentIdentityFile(agentIDPath, false)
	if err != nil {
		t.Fatal(err)
	}
	agentWallet, _, err := wallet.OpenAgentProtoWallet(agentIDPath)
	if err != nil {
		t.Fatal(err)
	}

	_, vendorPub := newEphemeralProtoWallet(t)
	vendorPubBytes, _ := hex.DecodeString(vendorPub)
	vendorAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(vendorPubBytes), false)
	vendorAddr := vendorAddrObj.AddressString
	vendorLock, _ := contracts.P2PKHLockingScript(vendorAddrObj.PublicKeyHash)
	vendorCanonDest, _, _ := spendpolicy.CanonicalDestination(vendorLock.Bytes())

	_, mangleDeniedPub := newEphemeralProtoWallet(t)
	mangleDeniedPubBytes, _ := hex.DecodeString(mangleDeniedPub)
	mangleDeniedAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(mangleDeniedPubBytes), false)
	mangleDeniedAddr := mangleDeniedAddrObj.AddressString
	mangleDeniedLock, _ := contracts.P2PKHLockingScript(mangleDeniedAddrObj.PublicKeyHash)
	mangleDeniedCanonDest, _, _ := spendpolicy.CanonicalDestination(mangleDeniedLock.Bytes())

	// Seed Law Book: Mangle allows <= 5,000 sats to vendorAddr, FORBIDS mangleDeniedAddr!
	if _, err := app.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "brc181-treasury",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`can_spend_sats(%q, %q, 4500)`, agentPub, vendorAddr),
			fmt.Sprintf(`can_spend_sats(%q, %q, 4100)`, agentPub, vendorAddr),
			fmt.Sprintf(`can_spend_sats(%q, %q, 2000)`, agentPub, vendorAddr),
			fmt.Sprintf(`can_spend_sats(%q, %q, 1000)`, agentPub, vendorAddr),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "brc181-treasury",
		Tier:   0,
		Domain: "general",
		Atoms:  []string{fmt.Sprintf(`forbid_spend_sats(%q, %q, 1000)`, agentPub, mangleDeniedAddr)},
	}); err != nil {
		t.Fatal(err)
	}

	// Create 50,000-sat 2-of-2 Spend Vault.
	if _, err := app.mem.CreateSpendVault(ctx, memory.CreateSpendVaultInput{
		ID:          "brc181-v1",
		Shard:       "brc181-treasury",
		AgentPubHex: agentPub,
		DepositSats: 50_000,
	}); err != nil {
		t.Fatal(err)
	}

	// Operator signs BRC-181 PolicyRecord:
	//   - per_tx_cap: 5000, period_cap: 9000, total_budget: 20000, max_fee: 300, cb_burst_per_s: 2
	//   - allowlists BOTH vendorAddr AND mangleDeniedAddr (so Mangle §5.4 tighten-only rollback is tested!)
	polEnv, err := app.mem.SignBRC181Policy(ctx, spendpolicy.PolicyRecord{
		Type:          spendpolicy.PolicyType,
		OriginToken:   agentPub,
		AccountID:     42,
		IssuedAt:      time.Now().Unix(),
		Nonce:         "1020304050607080",
		PerTxCap:      5000,
		PeriodCap:     9000,
		MaxFee:        300,
		PeriodWindowS: 3600,
		TotalBudget:   20_000,
		DestAllowlist: []string{vendorCanonDest, mangleDeniedCanonDest},
		RateLimit:     100,
		RateWindowS:   60,
		Purpose:       "Gate 2 + BRC-181 fused treasury",
		CBBurstPerS:   2,
	})
	if err != nil {
		t.Fatal(err)
	}

	opAF := authhttp.New(opWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	polRaw, _ := json.Marshal(polEnv)
	attachResp, err := opAF.Fetch(ctx, ts.URL+"/v1/vaults/brc181-v1/policy", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    polRaw,
	})
	if err != nil {
		t.Fatal(err)
	}
	attachBody, _ := io.ReadAll(attachResp.Body)
	_ = attachResp.Body.Close()
	if attachResp.StatusCode != http.StatusOK {
		t.Fatalf("attach vault policy HTTP %d: %s", attachResp.StatusCode, attachBody)
	}

	agentKR, err := app.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "brc181-treasury",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	agentAF := authhttp.New(agentWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())

	spendOnce := func(dest string, sats, fee uint64) (int, string) {
		prop, pErr := app.mem.PrepareVaultSpendProposal("brc181-v1", dest, sats, fee)
		if pErr != nil {
			t.Fatalf("PrepareVaultSpendProposal(%d): %v", sats, pErr)
		}
		sh, _ := hex.DecodeString(prop.SighashHex)
		sig, _, sErr := wallet.SignAgentIdentitySighash(agentIDPath, sh)
		if sErr != nil {
			t.Fatal(sErr)
		}
		body, _ := json.Marshal(map[string]any{
			"vaultId":       "brc181-v1",
			"unsignedTxHex": prop.UnsignedTxHex,
			"agentSigHex":   hex.EncodeToString(sig),
			"keyRing":       agentKR,
		})
		resp, err := agentAF.Fetch(ctx, ts.URL+"/v1/vaults/brc181-v1/cosign", &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. Spend 4500 + 250 fee = 4750 sats -> 200 OK (policySpentTotal=4750, burst=1/2).
	if code, body := spendOnce(vendorAddr, 4500, 250); code != http.StatusOK || !strings.Contains(body, `"policySpentTotal":4750`) {
		t.Fatalf("spend 1 failed: %d %s", code, body)
	}

	// 2a. Rapid-repeat drain attempt: another 4500 payout -> 4750 + 4500 = 9250 > period_cap (9000)!
	// Caught at BRC-181 §5.2 Check 7 ("over period cap") BEFORE Mangle or build!
	if code, body := spendOnce(vendorAddr, 4500, 250); code != http.StatusForbidden || !strings.Contains(body, "over period cap") {
		t.Fatalf("period cap payout drain should reject with 403 over period cap, got %d: %s", code, body)
	}
	// 2b. Fee-inclusive period-cap overflow: 4750 + 4100 = 8850 <= 9000 (passes Check 7),
	// then BRC-181 §5.3 post-build fee re-check catches 8850 + 250 fee = 9100 > 9000 ("period cap exceeded")!
	if code, body := spendOnce(vendorAddr, 4100, 250); code != http.StatusForbidden || !strings.Contains(body, "period cap exceeded") {
		t.Fatalf("post-build fee period cap overflow should reject with 403 period cap exceeded, got %d: %s", code, body)
	}

	// 3. Mangle §5.4 tighten-only check: destination IS in BRC-181 allowlist, but Mangle FORBIDS it!
	// BRC-181 reservation MUST roll back cleanly so policySpentTotal stays 4750!
	if code, body := spendOnce(mangleDeniedAddr, 1000, 250); code != http.StatusForbidden || !strings.Contains(body, "ERR_SPEND_NOT_PROVEN") {
		t.Fatalf("Mangle DENIED destination should fail 403 ERR_SPEND_NOT_PROVEN, got %d: %s", code, body)
	}
	snapAfterRollback, err := app.mem.GetVaultSpendPolicyStatus(ctx, "brc181-v1", 5*time.Minute)
	if err != nil || snapAfterRollback.SpentTotal != 4750 {
		t.Fatalf("Mangle rejection must roll back BRC-181 reservation to 4750, got %+v err=%v", snapAfterRollback, err)
	}

	// 4. Spend 2000 + 250 = 2250 -> 200 OK (spent=7000, burst=2/2).
	if code, body := spendOnce(vendorAddr, 2000, 250); code != http.StatusOK || !strings.Contains(body, `"policySpentTotal":7000`) {
		t.Fatalf("spend 2 failed: %d %s", code, body)
	}

	// 5. Third spend in same 1s (1000 + 250 = 8250 <= 9000) TRIPS cb_burst_per_s=2 and latches FREEZE!
	if code, body := spendOnce(vendorAddr, 1000, 250); code != http.StatusForbidden || !strings.Contains(body, "circuit breaker: burst") {
		t.Fatalf("burst breaker should trip 403, got %d: %s", code, body)
	}
	if code, body := spendOnce(vendorAddr, 1000, 250); code != http.StatusForbidden || !strings.Contains(body, "frozen: circuit breaker: burst") {
		t.Fatalf("latched freeze should reject at check 1, got %d: %s", code, body)
	}

	// 6. Attended operator unfreeze clears freeze cleanly via POST /v1/vaults/brc181-v1/unfreeze.
	ufResp, err := opAF.Fetch(ctx, ts.URL+"/v1/vaults/brc181-v1/unfreeze", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	_ = ufResp.Body.Close()
	if ufResp.StatusCode != http.StatusOK {
		t.Fatalf("unfreeze HTTP %d", ufResp.StatusCode)
	}

	// 7. Opt-in isolated BRC-100 headless create-action with constant-time X-Agent-Token!
	autoPol, err := app.mem.SignBRC181Policy(ctx, spendpolicy.PolicyRecord{
		Type:          spendpolicy.PolicyType,
		OriginToken:   "agt-headless-01",
		AccountID:     77,
		IssuedAt:      time.Now().Unix(),
		Nonce:         "aabbccddeeff0011",
		PerTxCap:      2000,
		PeriodCap:     10_000,
		MaxFee:        2000,
		PeriodWindowS: 3600,
		TotalBudget:   10_000,
		DestAllowlist: []string{vendorCanonDest},
		RateLimit:     50,
		RateWindowS:   60,
		Purpose:       "opt-in BRC-100 headless micropayments",
	})
	if err != nil {
		t.Fatal(err)
	}
	regBody, _ := json.Marshal(map[string]any{"envelope": autoPol, "mintBearerToken": true})
	regResp, err := opAF.Fetch(ctx, ts.URL+"/v1/agent-wallet/policy", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    regBody,
	})
	if err != nil {
		t.Fatal(err)
	}
	regOutRaw, _ := io.ReadAll(regResp.Body)
	_ = regResp.Body.Close()
	if regResp.StatusCode != http.StatusOK {
		t.Fatalf("register agent-wallet policy HTTP %d: %s", regResp.StatusCode, regOutRaw)
	}
	var regOut struct {
		AgentToken string `json:"agentToken"`
	}
	if err := json.Unmarshal(regOutRaw, &regOut); err != nil || !strings.HasPrefix(regOut.AgentToken, "agt_") {
		t.Fatalf("expected minted agt_ token, got %s", regOutRaw)
	}

	callAuto := func(token string, payload map[string]any) (int, string) {
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/agent-wallet/create-action", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-Agent-Token", token)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Bad X-Agent-Token -> 401 ERR_AGENT_TOKEN_INVALID
	if code, _ := callAuto("agt_bogus", map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("bad token should return 401, got %d", code)
	}
	// noSend: true -> 403 noSend on the autonomous path
	if code, body := callAuto(regOut.AgentToken, map[string]any{
		"noSend":  true,
		"outputs": []map[string]any{{"satoshis": 500, "lockingScriptHex": hex.EncodeToString(vendorLock.Bytes())}},
	}); code != http.StatusForbidden || !strings.Contains(body, "noSend on the autonomous path") {
		t.Fatalf("noSend must reject 403, got %d: %s", code, body)
	}
	// Valid allowlisted spend -> 200 OK with real txid!
	if code, body := callAuto(regOut.AgentToken, map[string]any{
		"outputs": []map[string]any{{"satoshis": 500, "lockingScriptHex": hex.EncodeToString(vendorLock.Bytes())}},
	}); code != http.StatusOK || !strings.Contains(body, `"txid"`) {
		t.Fatalf("valid autonomous createAction failed: %d %s", code, body)
	}
	_ = transaction.NewTransaction
}
