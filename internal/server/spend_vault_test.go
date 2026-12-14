package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/wallet"
)

func TestGate2_2of2VaultSpendEnforcementAndAdversarialDefenses(t *testing.T) {
	ctx := context.Background()
	opWallet, opPub := newEphemeralProtoWallet(t)

	app, _ := newTestAuthApp(t, Config{
		OperatorPubKey: opPub,
		ToolProfile:    "judge",
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Agent creates its own self-custodied BRC-100 identity file (zero server directory!).
	agentIDPath := filepath.Join(t.TempDir(), "treasury-bot.identity.json")
	agentPub, err := wallet.CreateAgentIdentityFile(agentIDPath, false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile: %v", err)
	}
	agentWallet, _, err := wallet.OpenAgentProtoWallet(agentIDPath)
	if err != nil {
		t.Fatalf("OpenAgentProtoWallet: %v", err)
	}

	// Generate two destination P2PKH addresses: one allowed vendor, one blacklisted attacker.
	_, allowedPub := newEphemeralProtoWallet(t)
	allowedPubBytes, _ := hex.DecodeString(allowedPub)
	allowedAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(allowedPubBytes), false)
	allowedAddr := allowedAddrObj.AddressString

	_, blockedPub := newEphemeralProtoWallet(t)
	blockedPubBytes, _ := hex.DecodeString(blockedPub)
	blockedAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(blockedPubBytes), false)
	blockedAddr := blockedAddrObj.AddressString

	// 2. Commit finance Law Book rules: allow <= 10,000 sats to allowed vendor; L0 forbid blacklisted address!
	if _, err := app.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "treasury",
		Tier:   0,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`sanctioned_dest(%q)`, blockedAddr),
		},
	}); err != nil {
		t.Fatalf("AssertFact L0: %v", err)
	}
	if _, err := app.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "treasury",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`spend_cap(%q, 10000)`, agentPub),
			fmt.Sprintf(`approved_vendor(%q, 4500)`, allowedAddr),
			fmt.Sprintf(`approved_vendor(%q, 1000)`, allowedAddr),
			fmt.Sprintf(`approved_vendor(%q, 15000)`, allowedAddr),
			fmt.Sprintf(`approved_vendor(%q, 2000)`, blockedAddr),
		},
	}); err != nil {
		t.Fatalf("AssertFact L25: %v", err)
	}
	if _, err := app.mem.CommitRules(ctx, memory.CommitRulesInput{
		Shard:  "treasury",
		Tier:   0,
		Domain: "general",
		Rules: []string{
			`forbid_spend_sats(A, Dest, Sats) :- approved_vendor(Dest, Sats), sanctioned_dest(Dest), spend_cap(A, _).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := app.mem.CommitRules(ctx, memory.CommitRulesInput{
		Shard:  "treasury",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`can_spend_sats(A, Dest, Sats) :- approved_vendor(Dest, Sats), spend_cap(A, Max), :le(Sats, Max), !sanctioned_dest(Dest).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	// 3. Deploy a linked L1 NektarAutomaton covenant (ARMED -> SPENT).
	if _, err := app.mem.DeployAutomaton(ctx, memory.DeployAutomatonInput{
		ID:           "vault-lock-1",
		Shard:        "treasury",
		InitialState: "ARMED",
		FinalStates:  []string{"SPENT"},
		Rules:        []memory.AutomatonRuleSpec{{FromState: "ARMED", Symbol: "PROVEN:can_spend_sats", ToState: "SPENT"}},
		LocalOnly:    true,
	}); err != nil {
		t.Fatalf("DeployAutomaton: %v", err)
	}

	// 4. Operator creates & funds a 50,000-sat 2-of-2 vault + issues holder-bound KeyRing for Agent.
	opAF := authhttp.New(opWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	createVaultBody, _ := json.Marshal(memory.CreateSpendVaultInput{
		ID:          "treasury-v1",
		Shard:       "treasury",
		AgentPubHex: agentPub,
		DepositSats: 50_000,
		AutomatonID: "vault-lock-1",
	})
	cvResp, err := opAF.Fetch(ctx, ts.URL+"/v1/vaults", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    createVaultBody,
	})
	if err != nil {
		t.Fatalf("POST /v1/vaults: %v", err)
	}
	cvRaw, _ := io.ReadAll(cvResp.Body)
	cvResp.Body.Close()
	if cvResp.StatusCode != http.StatusOK {
		t.Fatalf("create vault HTTP %d: %s", cvResp.StatusCode, cvRaw)
	}
	var vaultRec memory.SpendVaultRecord
	if err := json.Unmarshal(cvRaw, &vaultRec); err != nil || vaultRec.BalanceSats != 50_000 {
		t.Fatalf("unexpected vault record: %s", cvRaw)
	}

	agentKR, err := app.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "treasury",
			MinEpoch:       1,
			MaxEpoch:       5,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}

	agentAF := authhttp.New(agentWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())

	postCosign := func(unsignedHex, sigHex string) (int, string) {
		body, _ := json.Marshal(map[string]any{
			"vaultId":       "treasury-v1",
			"unsignedTxHex": unsignedHex,
			"agentSigHex":   sigHex,
			"keyRing":       agentKR,
		})
		resp, err := agentAF.Fetch(ctx, ts.URL+"/v1/vaults/treasury-v1/cosign", &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			t.Fatalf("cosign HTTP error: %v", err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// Helper to load vault prevOut for constructing custom adversarial raw txs.
	vaultLockBytes, _ := hex.DecodeString(vaultRec.LockingScriptHex)
	vaultLock := script.Script(vaultLockBytes)
	prevOut := &transaction.TransactionOutput{Satoshis: vaultRec.BalanceSats, LockingScript: &vaultLock}

	// ATTACK A: 1-of-2 agent-only spend attempt fails post-Chronicle Bitcoin Script VM mathematically!
	prop4500, err := app.mem.PrepareVaultSpendProposal("treasury-v1", allowedAddr, 4500, 250)
	if err != nil {
		t.Fatalf("PrepareVaultSpendProposal: %v", err)
	}
	sh4500, _ := hex.DecodeString(prop4500.SighashHex)
	agentSig4500, _, err := wallet.SignAgentIdentitySighash(agentIDPath, sh4500)
	if err != nil {
		t.Fatalf("SignAgentIdentitySighash: %v", err)
	}
	soloTx, _ := transaction.NewTransactionFromHex(prop4500.UnsignedTxHex)
	soloUnlock := &script.Script{}
	_ = soloUnlock.AppendOpcodes(script.Op0)
	_ = soloUnlock.AppendPushData(agentSig4500)
	_ = soloUnlock.AppendPushData(agentSig4500) // duplicated agent sig without Judge sig!
	soloTx.Inputs[0].UnlockingScript = soloUnlock
	if vmErr := contracts.VerifyInputScriptChronicle(soloTx, 0, prevOut); vmErr == nil {
		t.Fatal("CRITICAL: 1-of-2 agent-only transaction bypassed post-Chronicle Bitcoin Script VM!")
	}

	// ATTACK B: Miner-fee burn attack (1,000 sats external + 1,000 sats change = 48,000 sats fee burn!) -> 403 ERR_VAULT_EXCESSIVE_FEE
	feeBurnTx := transaction.NewTransaction()
	_ = feeBurnTx.AddInputFrom(vaultRec.TxID, vaultRec.Vout, vaultRec.LockingScriptHex, vaultRec.BalanceSats, nil)
	destLockAllowed, _ := contracts.P2PKHLockingScript(allowedAddrObj.PublicKeyHash)
	feeBurnTx.AddOutput(&transaction.TransactionOutput{Satoshis: 1000, LockingScript: destLockAllowed})
	feeBurnTx.AddOutput(&transaction.TransactionOutput{Satoshis: 1000, LockingScript: &vaultLock})
	shBurn, _ := contracts.CalcVaultInputSighash(feeBurnTx, 0, prevOut)
	sigBurn, _, _ := wallet.SignAgentIdentitySighash(agentIDPath, shBurn)
	if code, body := postCosign(feeBurnTx.Hex(), hex.EncodeToString(sigBurn)); code != http.StatusForbidden || !strings.Contains(body, "ERR_VAULT_EXCESSIVE_FEE") {
		t.Fatalf("miner-fee burn attack should return 403 ERR_VAULT_EXCESSIVE_FEE, got %d: %s", code, body)
	}

	// ATTACK C: Multi-output split bypass (100 sats to allowed + 900 sats to attacker + change) -> 400 ERR_VAULT_TX_TOPOLOGY
	splitTx := transaction.NewTransaction()
	_ = splitTx.AddInputFrom(vaultRec.TxID, vaultRec.Vout, vaultRec.LockingScriptHex, vaultRec.BalanceSats, nil)
	destLockBlocked, _ := contracts.P2PKHLockingScript(blockedAddrObj.PublicKeyHash)
	splitTx.AddOutput(&transaction.TransactionOutput{Satoshis: 100, LockingScript: destLockAllowed})
	splitTx.AddOutput(&transaction.TransactionOutput{Satoshis: 900, LockingScript: destLockBlocked})
	splitTx.AddOutput(&transaction.TransactionOutput{Satoshis: 48750, LockingScript: &vaultLock})
	shSplit, _ := contracts.CalcVaultInputSighash(splitTx, 0, prevOut)
	sigSplit, _, _ := wallet.SignAgentIdentitySighash(agentIDPath, shSplit)
	if code, body := postCosign(splitTx.Hex(), hex.EncodeToString(sigSplit)); code != http.StatusBadRequest || !strings.Contains(body, "ERR_VAULT_TX_TOPOLOGY") {
		t.Fatalf("multi-output split bypass should return 400 ERR_VAULT_TX_TOPOLOGY, got %d: %s", code, body)
	}

	// ATTACK D: Spend over cap (15,000 > 10,000) -> 403 ERR_SPEND_NOT_PROVEN (UNPROVABLE)
	propOver, err := app.mem.PrepareVaultSpendProposal("treasury-v1", allowedAddr, 15_000, 250)
	if err != nil {
		t.Fatal(err)
	}
	shOver, _ := hex.DecodeString(propOver.SighashHex)
	sigOver, _, _ := wallet.SignAgentIdentitySighash(agentIDPath, shOver)
	if code, body := postCosign(propOver.UnsignedTxHex, hex.EncodeToString(sigOver)); code != http.StatusForbidden || !strings.Contains(body, "ERR_SPEND_NOT_PROVEN") {
		t.Fatalf("over-cap spend should return 403 ERR_SPEND_NOT_PROVEN, got %d: %s", code, body)
	}

	// ATTACK E: Blacklisted destination (2,000 sats to sanctioned_dest) -> 403 ERR_SPEND_NOT_PROVEN (DENIED!)
	propDenied, err := app.mem.PrepareVaultSpendProposal("treasury-v1", blockedAddr, 2000, 250)
	if err != nil {
		t.Fatal(err)
	}
	shDenied, _ := hex.DecodeString(propDenied.SighashHex)
	sigDenied, _, _ := wallet.SignAgentIdentitySighash(agentIDPath, shDenied)
	if code, body := postCosign(propDenied.UnsignedTxHex, hex.EncodeToString(sigDenied)); code != http.StatusForbidden || !strings.Contains(body, "ERR_SPEND_NOT_PROVEN") || !strings.Contains(body, `"DENIED"`) {
		t.Fatalf("blacklisted dest should return 403 ERR_SPEND_NOT_PROVEN + DENIED, got %d: %s", code, body)
	}

	// ATTACK F + SUCCESS: Concurrent double-cosign race against the exact same UTXO!
	// Per-vault mutex MUST serialize them so exactly 1 succeeds (200 OK) and 1 fails (stale UTXO)!
	var wg sync.WaitGroup
	codes := make([]int, 2)
	bodies := make([]string, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			codes[idx], bodies[idx] = postCosign(prop4500.UnsignedTxHex, hex.EncodeToString(agentSig4500))
		}(i)
	}
	wg.Wait()

	okCount := 0
	var okBody string
	for i := range 2 {
		if codes[i] == http.StatusOK {
			okCount++
			okBody = bodies[i]
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent double-cosign race: expected exactly 1 HTTP 200 and 1 rejection, got codes=%v bodies=%v", codes, bodies)
	}
	var cosigned memory.CosignVaultSpendResult
	if err := json.Unmarshal([]byte(okBody), &cosigned); err != nil {
		t.Fatalf("decode cosign result: %v (%s)", err, okBody)
	}
	if cosigned.TxID == "" || cosigned.RemainingSats != 45_250 || cosigned.Adjudication == nil || cosigned.Adjudication.Verdict != core.VerdictProven {
		t.Fatalf("unexpected cosign result: %+v", cosigned)
	}
	if cosigned.Adjudication.ProofToken == "" {
		t.Fatal("expected self-contained nektarp1.* proofToken on co-signed spend")
	}

	// Verify linked NektarAutomaton advanced from ARMED -> SPENT!
	autoRec, err := app.mem.GetAutomaton("vault-lock-1")
	if err != nil || autoRec.CurrentLabel != "SPENT" || autoRec.StepCount != 1 {
		t.Fatalf("expected linked NektarAutomaton in SPENT (step 1), got %+v err=%v", autoRec, err)
	}

	// Verify revoked agent credential immediately fails subsequent spend!
	if _, _, err := app.mem.RevokeBorgMemberAndRotateEpoch(ctx, "", "treasury", agentPub); err != nil {
		t.Fatalf("revoke agent: %v", err)
	}
	propNext, err := app.mem.PrepareVaultSpendProposal("treasury-v1", allowedAddr, 1000, 250)
	if err != nil {
		t.Fatalf("PrepareVaultSpendProposal #2: %v", err)
	}
	shNext, _ := hex.DecodeString(propNext.SighashHex)
	sigNext, _, _ := wallet.SignAgentIdentitySighash(agentIDPath, shNext)
	if code, body := postCosign(propNext.UnsignedTxHex, hex.EncodeToString(sigNext)); code != http.StatusForbidden || !strings.Contains(body, "ERR_CREDENTIAL_REVOKED") {
		t.Fatalf("revoked agent should return 403 ERR_CREDENTIAL_REVOKED, got %d: %s", code, body)
	}
}

func TestGate2_VaultDustSighashAndAutomatonSplitBrainRecovery(t *testing.T) {
	ctx := context.Background()
	opWallet, opPub := newEphemeralProtoWallet(t)
	app, _ := newTestAuthApp(t, Config{
		OperatorPubKey: opPub,
		ToolProfile:    "judge",
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	agentIDPath := filepath.Join(t.TempDir(), "recovery-bot.identity.json")
	agentPub, err := wallet.CreateAgentIdentityFile(agentIDPath, false)
	if err != nil {
		t.Fatal(err)
	}
	agentWallet, _, err := wallet.OpenAgentProtoWallet(agentIDPath)
	if err != nil {
		t.Fatal(err)
	}

	_, destPub := newEphemeralProtoWallet(t)
	destPubBytes, _ := hex.DecodeString(destPub)
	destAddrObj, _ := script.NewAddressFromPublicKeyHash(core.Hash160(destPubBytes), false)
	destAddr := destAddrObj.AddressString
	destLock, _ := contracts.P2PKHLockingScript(destAddrObj.PublicKeyHash)

	if _, err := app.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "recovery",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`can_spend_sats(%q, %q, 4500)`, agentPub, destAddr),
			fmt.Sprintf(`can_spend_sats(%q, %q, 9550)`, agentPub, destAddr),
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Create a 10,000-sat vault linked to a NOT-YET-DEPLOYED automaton ("delayed-auto") to simulate
	// an automaton step failure right after the 2-of-2 vault spend broadcasts!
	vaultRec, err := app.mem.CreateSpendVault(ctx, memory.CreateSpendVaultInput{
		ID:          "recovery-v1",
		Shard:       "recovery",
		AgentPubHex: agentPub,
		DepositSats: 10_000,
		AutomatonID: "delayed-auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	agentKR, err := app.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "recovery",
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
	opAF := authhttp.New(opWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())

	postCosign := func(unsignedHex, sigHex string) (int, string) {
		body, _ := json.Marshal(map[string]any{
			"vaultId":       "recovery-v1",
			"unsignedTxHex": unsignedHex,
			"agentSigHex":   sigHex,
			"keyRing":       agentKR,
		})
		resp, err := agentAF.Fetch(ctx, ts.URL+"/v1/vaults/recovery-v1/cosign", &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 1. Dust change check: 10,000 - 9,550 - 250 = 200 sats (< 546 dust floor) MUST fail in BOTH Prepare & Cosign!
	if _, err := app.mem.PrepareVaultSpendProposal("recovery-v1", destAddr, 9550, 250); !errors.Is(err, memory.ErrVaultDustChange) {
		t.Fatalf("PrepareVaultSpendProposal dust change: expected ErrVaultDustChange, got %v", err)
	}
	vaultLockBytes, _ := hex.DecodeString(vaultRec.LockingScriptHex)
	vaultLock := script.Script(vaultLockBytes)
	prevOut := &transaction.TransactionOutput{Satoshis: vaultRec.BalanceSats, LockingScript: &vaultLock}
	dustTx := transaction.NewTransaction()
	_ = dustTx.AddInputFrom(vaultRec.TxID, vaultRec.Vout, vaultRec.LockingScriptHex, vaultRec.BalanceSats, nil)
	dustTx.AddOutput(&transaction.TransactionOutput{Satoshis: 9550, LockingScript: destLock})
	dustTx.AddOutput(&transaction.TransactionOutput{Satoshis: 200, LockingScript: &vaultLock})
	shDust, _ := contracts.CalcVaultInputSighash(dustTx, 0, prevOut)
	sigDust, _, _ := wallet.SignAgentIdentitySighash(agentIDPath, shDust)
	if code, body := postCosign(dustTx.Hex(), hex.EncodeToString(sigDust)); code != http.StatusBadRequest || !strings.Contains(body, "ERR_VAULT_DUST_CHANGE") {
		t.Fatalf("dust change cosign: expected 400 ERR_VAULT_DUST_CHANGE, got %d: %s", code, body)
	}

	// 2. Non-0x41 sighash byte (0x42 SIGHASH_NONE|FORKID and 0xc1 ANYONECANPAY|FORKID) MUST be rejected!
	prop, err := app.mem.PrepareVaultSpendProposal("recovery-v1", destAddr, 4500, 250)
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := hex.DecodeString(prop.SighashHex)
	validSig, _, err := wallet.SignAgentIdentitySighash(agentIDPath, sh)
	if err != nil {
		t.Fatal(err)
	}
	for _, badFlag := range []byte{0x42, 0x43, 0xc1} {
		badSig := append([]byte(nil), validSig...)
		badSig[len(badSig)-1] = badFlag
		if code, body := postCosign(prop.UnsignedTxHex, hex.EncodeToString(badSig)); code != http.StatusForbidden || !strings.Contains(body, "ERR_VAULT_PARTIAL_SIG") {
			t.Fatalf("sighash flag 0x%02x should return 403 ERR_VAULT_PARTIAL_SIG, got %d: %s", badFlag, code, body)
		}
	}

	// 3. Split-brain recovery: valid 4500-sat spend broadcasts & persists new change outpoint (5250 sats)
	// even though linked automaton "delayed-auto" does not exist yet — queuing a retryable PendingAutomatonStep!
	code, body := postCosign(prop.UnsignedTxHex, hex.EncodeToString(validSig))
	if code != http.StatusOK {
		t.Fatalf("expected 200 OK with pending automaton step, got %d: %s", code, body)
	}
	var res memory.CosignVaultSpendResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.TxID == "" || res.RemainingSats != 5250 || !res.AutomatonStepPending || res.AutomatonStepError == "" {
		t.Fatalf("expected broadcast txid + 5250 remaining + automatonStepPending=true, got %+v", res)
	}
	persisted, err := app.mem.GetSpendVault("recovery-v1")
	if err != nil {
		t.Fatal(err)
	}
	if persisted.TxID != res.TxID || persisted.BalanceSats != 5250 || len(persisted.PendingAutomatonSteps) != 1 {
		t.Fatalf("vault change UTXO or pending automaton step not persisted atomically: %+v", persisted)
	}

	// 4. Deploy "delayed-auto" now and replay pending steps via POST /v1/vaults/{id}/retry-automaton!
	if _, err := app.mem.DeployAutomaton(ctx, memory.DeployAutomatonInput{
		ID:           "delayed-auto",
		Shard:        "recovery",
		InitialState: "ARMED",
		FinalStates:  []string{"SPENT"},
		Rules:        []memory.AutomatonRuleSpec{{FromState: "ARMED", Symbol: "PROVEN:can_spend_sats", ToState: "SPENT"}},
		LocalOnly:    true,
	}); err != nil {
		t.Fatal(err)
	}
	rResp, err := opAF.Fetch(ctx, ts.URL+"/v1/vaults/recovery-v1/retry-automaton", &authhttp.SimplifiedFetchRequestOptions{
		Method: http.MethodPost,
	})
	if err != nil {
		t.Fatal(err)
	}
	rRaw, _ := io.ReadAll(rResp.Body)
	rResp.Body.Close()
	if rResp.StatusCode != http.StatusOK {
		t.Fatalf("retry-automaton HTTP %d: %s", rResp.StatusCode, rRaw)
	}
	afterVault, err := app.mem.GetSpendVault("recovery-v1")
	if err != nil || len(afterVault.PendingAutomatonSteps) != 0 {
		t.Fatalf("expected PendingAutomatonSteps drained to 0, got %+v err=%v", afterVault, err)
	}
	autoRec, err := app.mem.GetAutomaton("delayed-auto")
	if err != nil || autoRec.CurrentLabel != "SPENT" || autoRec.StepCount != 1 {
		t.Fatalf("expected delayed-auto advanced to SPENT after retry, got %+v err=%v", autoRec, err)
	}
}
