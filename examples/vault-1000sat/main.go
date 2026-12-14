package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/bsv-blockchain/go-sdk/script"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"github.com/kryptokrates/nektar-core/wallet"
)

func main() {
	netFlag := flag.String("network", "memory", "BSV network: memory (instant zero-cost default) | testnet | main")
	dataDir := flag.String("data-dir", "", "Optional persistent data directory (required for funded testnet/main wallet)")
	destFlag := flag.String("to", "", "Optional destination BSV P2PKH address (auto-generated on memory network)")
	depositSats := flag.Uint64("deposit", 5000, "Initial 2-of-2 Spend Vault deposit in satoshis")
	outFile := flag.String("out", "vault-proven.receipt.json", "Path to write the offline-verifiable .receipt.json bundle")
	flag.Parse()

	if err := run(context.Background(), *netFlag, *dataDir, *destFlag, *depositSats, *outFile); err != nil {
		log.Fatal(err)
	}
}

type vaultDemoEnv struct {
	svc         *memory.Service
	serverURL   string
	vaultID     string
	destAddr    string
	agentIDPath string
	agentKR     *lattice.KeyRing
	opAF        *authhttp.AuthFetch
	agentAF     *authhttp.AuthFetch
}

func resolveDemoDestAddress(tmpDir, network, destAddr string) (string, error) {
	if s := strings.TrimSpace(destAddr); s != "" {
		return s, nil
	}
	payeeIDPath := filepath.Join(tmpDir, "payee.identity.json")
	payeePubHex, err := wallet.CreateAgentIdentityFile(payeeIDPath, false)
	if err != nil {
		return "", err
	}
	payeePubBytes, err := hex.DecodeString(payeePubHex)
	if err != nil {
		return "", err
	}
	isMain := core.NormalizeNetwork(network) == "main"
	addrObj, err := script.NewAddressFromPublicKeyHash(core.Hash160(payeePubBytes), isMain)
	if err != nil {
		return "", err
	}
	return addrObj.AddressString, nil
}

func seedVaultDemoRules(ctx context.Context, svc *memory.Service, destAddr, agentPubHex string) (*lattice.KeyRing, error) {
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "vault-demo",
		Tier:   0,
		Domain: "general",
		Atoms: []string{
			fmt.Sprintf(`allowed_payee(%q)`, destAddr),
			fmt.Sprintf(`invoice_approved(%q, %q, 600)`, agentPubHex, destAddr),
			fmt.Sprintf(`invoice_approved(%q, %q, 400)`, agentPubHex, destAddr),
			fmt.Sprintf(`invoice_approved(%q, %q, 1200)`, agentPubHex, destAddr),
			`max_invoice_sats(1000)`,
		},
	}); err != nil {
		return nil, err
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard:  "vault-demo",
		Tier:   0,
		Domain: "general",
		Rules:  []string{`can_spend_sats(A, Dest, Amt) :- invoice_approved(A, Dest, Amt), allowed_payee(Dest), max_invoice_sats(Cap), :le(Amt, Cap), !revoked(A).`},
	}); err != nil {
		return nil, err
	}
	return svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "vault-demo",
			MinEpoch:       1,
			MaxEpoch:       10,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"general"},
		}},
	})
}

func (e *vaultDemoEnv) proposeAndCosign(ctx context.Context, amt, fee uint64) (int, []byte, error) {
	prop, err := e.svc.PrepareVaultSpendProposal(e.vaultID, e.destAddr, amt, fee)
	if err != nil {
		return 0, nil, fmt.Errorf("propose(%d): %w", amt, err)
	}
	sh32, err := hex.DecodeString(prop.SighashHex)
	if err != nil {
		return 0, nil, err
	}
	sig, _, err := wallet.SignAgentIdentitySighash(e.agentIDPath, sh32)
	if err != nil {
		return 0, nil, fmt.Errorf("agent partial sign: %w", err)
	}
	raw, _ := json.Marshal(map[string]any{
		"vaultId":       e.vaultID,
		"unsignedTxHex": prop.UnsignedTxHex,
		"agentSigHex":   hex.EncodeToString(sig),
		"keyRing":       e.agentKR,
	})
	resp, err := e.agentAF.Fetch(ctx, e.serverURL+"/v1/vaults/"+e.vaultID+"/cosign", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    raw,
	})
	if err != nil {
		return 0, nil, fmt.Errorf("cosign HTTP error: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, nil
}

func runScene1ValidSpend(ctx context.Context, env *vaultDemoEnv, outReceiptPath string) error {
	code1, body1, err := env.proposeAndCosign(ctx, 600, 250)
	if err != nil {
		return err
	}
	if code1 != http.StatusOK {
		return fmt.Errorf("scene 1 valid spend failed (%d): %s", code1, body1)
	}
	var res1 memory.CosignVaultSpendResult
	if err := json.Unmarshal(body1, &res1); err != nil {
		return err
	}
	fmt.Printf("[1. Valid 600-sat Spend] HTTP %d\n", code1)
	fmt.Printf("    txid=%s remaining=%d sats policySpentTotal=%d sats\n", res1.TxID, res1.RemainingSats, res1.PolicySpentTotal)
	fmt.Printf("    receiptToken=%s\n\n", res1.Adjudication.ReceiptToken)

	if res1.Adjudication != nil && res1.Adjudication.Bundle != nil {
		bundleBytes, err := json.MarshalIndent(res1.Adjudication.Bundle, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Clean(outReceiptPath), bundleBytes, 0o600)
	}
	return nil
}

func runScene2RateLimitBlock(ctx context.Context, env *vaultDemoEnv) error {
	code2, body2, err := env.proposeAndCosign(ctx, 400, 250)
	if err != nil {
		return err
	}
	fmt.Printf("[2. Immediate Repeat Spend (400 sats)] HTTP %d\n", code2)
	var err2 map[string]any
	_ = json.Unmarshal(body2, &err2)
	if fail2, ok := err2["failure"].(map[string]any); ok {
		fmt.Printf("    BRC-326 class=%s fault=%s retry=%s title=%q\n", fail2["class"], fail2["fault"], fail2["retry"], fail2["title"])
	}
	fmt.Printf("    reason=%v\n\n", err2["policyReason"])
	return nil
}

func runScene3EscalateAndReentry(ctx context.Context, env *vaultDemoEnv) error {
	code3, body3, err := env.proposeAndCosign(ctx, 1200, 250)
	if err != nil {
		return err
	}
	var esc3 map[string]any
	_ = json.Unmarshal(body3, &esc3)
	fmt.Printf("[3. Over-Cap Spend (1,200 > 1,000 sats)] HTTP %d status=%v escalationId=%v\n", code3, esc3["status"], esc3["escalationId"])
	escID, _ := esc3["escalationId"].(string)
	if escID == "" {
		return nil
	}
	decRaw, _ := json.Marshal(map[string]any{"approve": true, "note": "demo Check-1 re-entry"})
	decResp, err := env.opAF.Fetch(ctx, env.serverURL+"/v1/escalations/"+escID+"/decide", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    decRaw,
	})
	if err != nil {
		return err
	}
	decBody, _ := io.ReadAll(decResp.Body)
	_ = decResp.Body.Close()
	var decOut map[string]any
	_ = json.Unmarshal(decBody, &decOut)
	fmt.Printf("    Operator clicked Approve -> Check-1 re-entry status=%v\n", decOut["status"])
	if df, ok := decOut["failure"].(map[string]any); ok {
		fmt.Printf("    Downstream guard enforced: BRC-326 class=%s title=%q\n\n", df["class"], df["title"])
	}
	return nil
}

func runScene4OfflineVerify(ctx context.Context, outReceiptPath string) error {
	bundleRaw, err := os.ReadFile(filepath.Clean(outReceiptPath))
	if err != nil {
		return err
	}
	var bundle verifycore.AuditBundle
	if err := json.Unmarshal(bundleRaw, &bundle); err != nil {
		return err
	}
	vr, err := verifycore.VerifyAuditBundle(ctx, &bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil {
		return fmt.Errorf("offline verifycore failed: %w", err)
	}
	if !vr.OK {
		return fmt.Errorf("offline verifycore rejected bundle: vr=%+v", vr)
	}
	queryAtom := ""
	if bundle.Adjudication != nil {
		queryAtom = bundle.Adjudication.QueryAtom
	}
	fmt.Printf("[4. Offline Verification (%s)]\n", outReceiptPath)
	fmt.Printf("    OK=true verdict=%s adjudication=%s derivations=%d query=%s\n", vr.Verdict, vr.AdjudicationVerdict, vr.DerivationsVerified, queryAtom)
	fmt.Printf("    Drop %s into https://nektar.run/verify or http://127.0.0.1:18440/verify to verify in browser WASM!\n", outReceiptPath)
	return nil
}

func setupDemoVaultAndPolicy(ctx context.Context, svc *memory.Service, network, agentPubHex, resolvedDest string, depositSats uint64) (string, error) {
	vaultID := "demo-vault-1000"
	vault, err := svc.CreateSpendVault(ctx, memory.CreateSpendVaultInput{
		ID:          vaultID,
		Shard:       "vault-demo",
		AgentPubHex: agentPubHex,
		DepositSats: depositSats,
		MaxFeeSats:  500,
	})
	if err != nil {
		return "", fmt.Errorf("create 2-of-2 vault (ensure wallet funded for %s): %w", network, err)
	}
	polRes, err := svc.SignAndAttachVaultPolicy(ctx, vaultID, memory.SignVaultPolicyInput{
		AccountID:         1,
		PerTxCap:          1000,
		PeriodCap:         2000,
		PeriodWindowS:     3600,
		TotalBudget:       4000,
		MaxFee:            500,
		RateLimit:         1,
		RateWindowS:       60,
		EscalateOverPerTx: true,
		AllowDestinations: []string{resolvedDest},
		Purpose:           "1000-sat Gate 2 Vault Demo",
	})
	if err != nil {
		return "", err
	}
	fmt.Printf("=== Nektar 1,000-Sat Gate 2 Spend Vault Demo (%s) ===\n", network)
	fmt.Printf("Vault ID     : %s (deposit=%d sats, utxo=%s:%d)\n", vault.ID, vault.BalanceSats, vault.TxID, vault.Vout)
	fmt.Printf("Allowed Payee: %s\n", resolvedDest)
	fmt.Printf("BRC-181 Pin  : %s (per_tx=1000, rate_limit=1/60s, escalate_over_per_tx=true)\n\n", polRes.Vault.SpendPolicyDigestHex)
	return vaultID, nil
}

func run(ctx context.Context, network, dataDir, destAddr string, depositSats uint64, outReceiptPath string) error {
	tmpDir, err := os.MkdirTemp("", "nektar-vault-1000sat-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	effDataDir := strings.TrimSpace(dataDir)
	dbPath := ":memory:"
	if effDataDir == "" {
		effDataDir = filepath.Join(tmpDir, "node")
	} else {
		dbPath = filepath.Join(effDataDir, "nektar.sqlite")
	}

	db, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: network, DataDir: effDataDir})
	if err != nil {
		return err
	}
	defer func() { _ = port.Close() }()
	svc, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		return err
	}

	opIDPath := filepath.Join(tmpDir, "operator.identity.json")
	opPubHex, err := wallet.CreateAgentIdentityFile(opIDPath, false)
	if err != nil {
		return err
	}
	opPW, _, err := wallet.OpenAgentProtoWallet(opIDPath)
	if err != nil {
		return err
	}

	agentIDPath := filepath.Join(tmpDir, "vault-agent.identity.json")
	agentPubHex, err := wallet.CreateAgentIdentityFile(agentIDPath, false)
	if err != nil {
		return err
	}
	agentPW, _, err := wallet.OpenAgentProtoWallet(agentIDPath)
	if err != nil {
		return err
	}

	resolvedDest, err := resolveDemoDestAddress(tmpDir, network, destAddr)
	if err != nil {
		return err
	}

	app, err := server.NewApp(svc, server.Config{
		DataDir:        effDataDir,
		OperatorPubKey: opPubHex,
		ToolProfile:    "judge",
	})
	if err != nil {
		return err
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	agentKR, err := seedVaultDemoRules(ctx, svc, resolvedDest, agentPubHex)
	if err != nil {
		return err
	}
	vaultID, err := setupDemoVaultAndPolicy(ctx, svc, network, agentPubHex, resolvedDest, depositSats)
	if err != nil {
		return err
	}

	env := &vaultDemoEnv{
		svc:         svc,
		serverURL:   ts.URL,
		vaultID:     vaultID,
		destAddr:    resolvedDest,
		agentIDPath: agentIDPath,
		agentKR:     agentKR,
		opAF:        authhttp.New(opPW, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging()),
		agentAF:     authhttp.New(agentPW, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging()),
	}
	if err := runScene1ValidSpend(ctx, env, outReceiptPath); err != nil {
		return err
	}
	if err := runScene2RateLimitBlock(ctx, env); err != nil {
		return err
	}
	if err := runScene3EscalateAndReentry(ctx, env); err != nil {
		return err
	}
	return runScene4OfflineVerify(ctx, outReceiptPath)
}
