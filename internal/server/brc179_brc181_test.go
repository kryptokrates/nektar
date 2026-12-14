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

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar-core/wallet"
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
			fmt.Sprintf(`can_spend_sats(%q, %q, 500)`, agentPub, vendorAddr),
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

	// 5. Next rapid spend(s) within 1s (500 + 250 = 750 sats each, staying <= 9000 period cap)
	// MUST trip cb_burst_per_s=2 and latch FREEZE! Under slow -race runners, step 1 may have aged
	// past the 1s sliding window while steps 2a-3 ran, so allow up to 2 back-to-back 500-sat spends
	// right after step 4 to deterministically exceed 2/s inside the live 1s window.
	tripped := false
	for attempt := 0; attempt < 2; attempt++ {
		code, body := spendOnce(vendorAddr, 500, 250)
		if code == http.StatusForbidden && strings.Contains(body, "circuit breaker: burst") {
			tripped = true
			break
		}
		if code != http.StatusOK {
			t.Fatalf("burst setup spend %d failed unexpectedly: %d %s", attempt+1, code, body)
		}
	}
	if !tripped {
		t.Fatalf("burst breaker should trip 403 within back-to-back spends after spend 2")
	}
	if code, body := spendOnce(vendorAddr, 500, 250); code != http.StatusForbidden || !strings.Contains(body, "frozen: circuit breaker: burst") {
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

func TestBRC326_And_BRC181AttendedEscalationsLifecycle(t *testing.T) {
	ctx := context.Background()
	opPW, opPubHex := newEphemeralProtoWallet(t)
	app, _ := newTestAuthApp(t, Config{
		OperatorPubKey: opPubHex,
		ToolProfile:    "judge",
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	agentIDPath := filepath.Join(t.TempDir(), "esc-agent.identity.json")
	agentPubHex, err := wallet.CreateAgentIdentityFile(agentIDPath, false)
	if err != nil {
		t.Fatal(err)
	}
	agentPW, _, err := wallet.OpenAgentProtoWallet(agentIDPath)
	if err != nil {
		t.Fatal(err)
	}

	opAF := authhttp.New(opPW, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	agentAF := authhttp.New(agentPW, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())

	_, vendorPub := newEphemeralProtoWallet(t)
	vendorPubBytes, _ := hex.DecodeString(vendorPub)
	vendorAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(vendorPubBytes), false)
	vendorAddr := vendorAddrObj.AddressString

	_, offPub := newEphemeralProtoWallet(t)
	offPubBytes, _ := hex.DecodeString(offPub)
	offAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(offPubBytes), false)
	offAddr := offAddrObj.AddressString

	// Seed Law Book allowing spends up to 5000 sats to either payee so Mangle permits Check-1 re-entry.
	if _, err := app.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "treasury-esc",
		Tier:   0,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`can_spend_sats(%q, %q, 1500)`, agentPubHex, vendorAddr),
			fmt.Sprintf(`can_spend_sats(%q, %q, 1500)`, agentPubHex, offAddr),
		},
	}); err != nil {
		t.Fatal(err)
	}

	agentKR, err := app.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard: "treasury-esc", MinEpoch: 1, MaxEpoch: 10, AllowedTiers: []int{0, 25}, AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create 2-of-2 vault and attach BRC-181 policy via guided POST /v1/vaults/{id}/policy/sign-attach!
	if _, err := app.mem.CreateSpendVault(ctx, memory.CreateSpendVaultInput{
		ID: "esc-v1", Shard: "treasury-esc", AgentPubHex: agentPubHex, DepositSats: 20_000, MaxFeeSats: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	signAttach := func(in map[string]any) (int, string) {
		raw, _ := json.Marshal(in)
		resp, err := opAF.Fetch(ctx, ts.URL+"/v1/vaults/esc-v1/policy/sign-attach", &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    raw,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := signAttach(map[string]any{
		"accountId":            31,
		"perTxCap":             1000,
		"periodCap":            5000,
		"totalBudget":          10_000,
		"maxFee":               500,
		"rateLimit":            20,
		"allowDestinations":    []string{vendorAddr},
		"escalateOverPerTx":    true,
		"escalateOffAllowlist": true,
	}); code != http.StatusOK || !strings.Contains(body, `"policyDigestHex"`) && !strings.Contains(body, `"spendPolicyDigestHex"`) {
		t.Fatalf("sign-attach failed: %d %s", code, body)
	}

	proposeAndCosign := func(dest string, amt, fee uint64) (int, map[string]any) {
		prop, err := app.mem.PrepareVaultSpendProposal("esc-v1", dest, amt, fee)
		if err != nil {
			t.Fatalf("propose(%d): %v", amt, err)
		}
		sh32, _ := hex.DecodeString(prop.SighashHex)
		sig, _, err := wallet.SignAgentIdentitySighash(agentIDPath, sh32)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{
			"vaultId": "esc-v1", "unsignedTxHex": prop.UnsignedTxHex,
			"agentSigHex": hex.EncodeToString(sig), "keyRing": agentKR,
		})
		resp, err := agentAF.Fetch(ctx, ts.URL+"/v1/vaults/esc-v1/cosign", &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    raw,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var parsed map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		return resp.StatusCode, parsed
	}

	// 2. Agent attempts 1,500 sats to offAddr -> hits BOTH Check 4 + Check 5 -> HTTP 202 ESCALATED_PENDING_APPROVAL!
	code, escResp := proposeAndCosign(offAddr, 1500, 250)
	if code != http.StatusAccepted || escResp["code"] != "ERR_BRC181_ESCALATED" || escResp["escalationKind"] != "over_per_tx_and_off_allowlist" {
		t.Fatalf("expected 202 combined escalation, got %d %+v", code, escResp)
	}
	escID1, _ := escResp["escalationId"].(string)

	// 3. GET /v1/escalations returns sanitized summary WITHOUT leaking KeyRing / request_json!
	listResp, err := opAF.Fetch(ctx, ts.URL+"/v1/escalations?status=pending", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	listRaw, _ := io.ReadAll(listResp.Body)
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(listRaw), escID1) || strings.Contains(string(listRaw), "unsignedTxHex") || strings.Contains(string(listRaw), "keyRing") {
		t.Fatalf("GET /v1/escalations invalid or leaked secret payload: %d %s", listResp.StatusCode, listRaw)
	}

	decide := func(id string, approve bool, note string) (int, map[string]any) {
		raw, _ := json.Marshal(map[string]any{"approve": approve, "note": note})
		resp, err := opAF.Fetch(ctx, ts.URL+"/v1/escalations/"+id+"/decide", &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    raw,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 4. Operator DECLINES escID1 -> BRC-326 `permission-denied` (`fault: user`), NOT `policy-blocked`!
	dCode, dOut := decide(escID1, false, "unrecognized recipient")
	failObj, _ := dOut["failure"].(map[string]any)
	if dCode != http.StatusOK || dOut["status"] != "denied" || failObj["class"] != "permission-denied" || failObj["fault"] != "user" {
		t.Fatalf("expected BRC-326 permission-denied on decline, got %d %+v", dCode, dOut)
	}
	// Double-click / second decide on already-decided escalation -> 409 Conflict!
	if dupCode, _ := decide(escID1, true, "dup"); dupCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate decide, got %d", dupCode)
	}
	// Confirm SQLite request_json was scrubbed to "{}"!
	if rawRow, ok, _ := app.mem.DB().GetBRC181Escalation(escID1); !ok || string(rawRow.RequestJSON) != "{}" {
		t.Fatalf("expected scrubbed request_json='{}', got %q", string(rawRow.RequestJSON))
	}

	// 5. Escalation #2 -> operator APPROVES -> Check-1 re-entry succeeds, broadcasts L1 txid, debits 1,750 sats!
	code2, escResp2 := proposeAndCosign(offAddr, 1500, 250)
	if code2 != http.StatusAccepted {
		t.Fatalf("expected 202 on esc #2, got %d %+v", code2, escResp2)
	}
	escID2, _ := escResp2["escalationId"].(string)
	aCode, aOut := decide(escID2, true, "verified invoice")
	if aCode != http.StatusOK || aOut["status"] != "approved_executed" {
		t.Fatalf("expected approved_executed on Check-1 re-entry, got %d %+v", aCode, aOut)
	}
	snap, err := app.mem.GetVaultSpendPolicyStatus(ctx, "esc-v1", 5*time.Minute)
	if err != nil || snap.SpentTotal != 1750 {
		t.Fatalf("expected atomic debit 1750 after Check-1 re-entry approval, got %+v err=%v", snap, err)
	}

	// 6. Escalation #3 -> policy changes while pending -> Check-1 re-entry MUST fail closed with ERR_ESCALATION_POLICY_CHANGED (`policy-blocked`)!
	code3, escResp3 := proposeAndCosign(vendorAddr, 1500, 250)
	if code3 != http.StatusAccepted {
		t.Fatalf("expected 202 on esc #3, got %d %+v", code3, escResp3)
	}
	escID3, _ := escResp3["escalationId"].(string)
	// Dry-run diff preview first, then supersede policy with tighter caps!
	dc, dBody := signAttach(map[string]any{
		"dryRun":            true,
		"perTxCap":          1200,
		"periodCap":         5000,
		"totalBudget":       10_000,
		"maxFee":            500,
		"allowDestinations": []string{vendorAddr},
	})
	var dryOut struct {
		DryRun bool `json:"dryRun"`
		Diff   struct {
			WidenedBounds []string `json:"widenedBounds"`
		} `json:"diff"`
	}
	if err := json.Unmarshal([]byte(dBody), &dryOut); err != nil || dc != http.StatusOK || !dryOut.DryRun || len(dryOut.Diff.WidenedBounds) == 0 || dryOut.Diff.WidenedBounds[0] != "per_tx_cap: 1000 -> 1200" {
		t.Fatalf("expected BRC-181 §8 widened-bounds diff on dryRun, got %d %s", dc, dBody)
	}
	if sc, sBody := signAttach(map[string]any{
		"perTxCap":          800,
		"periodCap":         5000,
		"totalBudget":       10_000,
		"maxFee":            500,
		"allowDestinations": []string{vendorAddr},
	}); sc != http.StatusOK {
		t.Fatalf("policy supersession failed: %d %s", sc, sBody)
	}
	pCode, pOut := decide(escID3, true, "approve stale")
	pFail, _ := pOut["failure"].(map[string]any)
	if pCode != http.StatusOK || pOut["status"] != "approved_rejected_on_reentry" || pFail["class"] != "policy-blocked" || pFail["code"] != "ERR_ESCALATION_POLICY_CHANGED" {
		t.Fatalf("expected policy-changed drift guard rejection, got %d %+v", pCode, pOut)
	}

	// 7. Verify BRC-326 `policy-blocked` envelope on blocked BRC-179 capability (fires BEFORE BRC-104 auth)!
	capResp, err := ts.Client().Post(ts.URL+"/v1/agent-wallet/create-action", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var capOut map[string]any
	_ = json.NewDecoder(capResp.Body).Decode(&capOut)
	_ = capResp.Body.Close()
	capFail, _ := capOut["failure"].(map[string]any)
	if capResp.StatusCode != http.StatusForbidden || capFail["class"] != "policy-blocked" || capFail["source"] != "brc179-manifest" {
		t.Fatalf("expected BRC-326 policy-blocked on BRC-179 denial, got %d %+v", capResp.StatusCode, capOut)
	}
}
