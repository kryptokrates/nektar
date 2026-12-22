package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/bsv-blockchain/go-sdk/script"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
)

func walletVault(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(`nektar wallet vault — Non-custodial 2-of-2 policy-cosigned BSV Spend Vaults & BRC-181 Policies

Subcommands:
  nektar wallet vault create        -id <id> -ledger <shard> -agent-pub <66hex> -sats <n> [-automaton <id>] [-max-fee <n>]
  nektar wallet vault list          [-ledger <shard>]
  nektar wallet vault spend         -credential <agent.cred.json> -vault <id> -to <bsvAddr> -sats <n> [-fee <n>] [-server <url>]
  nektar wallet vault policy-sign   -origin <agentPubHex> -account <id> -per-tx <n> -period <n> -total <n> -max-fee <n> -allow <addr|p2pkh:|script:,...> [-escalate-over-per-tx] [-escalate-off-allowlist] [-o policy.json]
  nektar wallet vault policy-attach -vault <id> -policy <policy.json>
  nektar wallet vault freeze        -vault <id> [-reason <text>]
  nektar wallet vault unfreeze      -vault <id>
  nektar wallet vault escalations   [-status pending] [-vault <id>]
  nektar wallet vault decide        -id <escId> -approve | -deny [-note <text>]
  nektar wallet vault reconcile     -vault <id> -seq <n>`)
		return nil
	}
	switch args[0] {
	case "create":
		return walletVaultCreate(args[1:])
	case "list":
		return walletVaultList(args[1:])
	case "spend":
		return walletVaultSpend(args[1:])
	case "policy-sign":
		return walletVaultPolicySign(args[1:])
	case "policy-attach":
		return walletVaultPolicyAttach(args[1:])
	case "freeze":
		return walletVaultFreeze(args[1:], true)
	case "unfreeze":
		return walletVaultFreeze(args[1:], false)
	case "escalations":
		return walletVaultEscalations(args[1:])
	case "decide":
		return walletVaultDecide(args[1:])
	case "reconcile":
		return walletVaultReconcile(args[1:])
	default:
		return fmt.Errorf("unknown wallet vault subcommand %q (expected create|list|spend|policy-sign|policy-attach|freeze|unfreeze|escalations|decide|reconcile)", args[0])
	}
}

func walletVaultCreate(args []string) error {
	fs := flag.NewFlagSet("wallet vault create", flag.ContinueOnError)
	id := fs.String("id", "", "Unique vault identifier (e.g. treasury-1)")
	ledger := fs.String("ledger", "default", "Governing Law Book ledger/shard")
	agentPub := fs.String("agent-pub", "", "Agent compressed 66-hex secp256k1 pubkey")
	sats := fs.Uint64("sats", 0, "Initial deposit amount in satoshis")
	pred := fs.String("predicate", "can_spend_sats", "Positive Mangle spend predicate")
	prohib := fs.String("prohibition", "forbid_spend_sats", "L0 Mangle prohibition predicate")
	maxFee := fs.Uint64("max-fee", 0, "Optional maximum implied miner fee in satoshis (0 = auto cap)")
	autoID := fs.String("automaton", "", "Optional linked L1 NektarAutomaton ID")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/vaults", judge.CreateSpendVaultInput{
			ID:                   *id,
			Shard:                *ledger,
			AgentPubHex:          *agentPub,
			DepositSats:          *sats,
			Predicate:            *pred,
			ProhibitionPredicate: *prohib,
			MaxFeeSats:           *maxFee,
			AutomatonID:          *autoID,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	rec, err := rt.mem.CreateSpendVault(ctx, judge.CreateSpendVaultInput{
		ID:                   *id,
		Shard:                *ledger,
		AgentPubHex:          *agentPub,
		DepositSats:          *sats,
		Predicate:            *pred,
		ProhibitionPredicate: *prohib,
		MaxFeeSats:           *maxFee,
		AutomatonID:          *autoID,
	})
	if err != nil {
		return err
	}
	return printPrettyJSON(rec)
}

func walletVaultList(args []string) error {
	fs := flag.NewFlagSet("wallet vault list", flag.ContinueOnError)
	ledger := fs.String("ledger", "", "Optional Law Book shard filter")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		path := "/v1/vaults"
		if strings.TrimSpace(*ledger) != "" {
			path += "?shard=" + url.QueryEscape(strings.TrimSpace(*ledger))
		}
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, path, nil)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	items, err := rt.mem.ListSpendVaults(*ledger)
	if err != nil {
		return err
	}
	return printPrettyJSON(map[string]any{"count": len(items), "vaults": items})
}

func postVaultBRC104JSON(ctx context.Context, af *authhttp.AuthFetch, url string, payload any) ([]byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	resp, err := af.Fetch(ctx, url, &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    bodyBytes,
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func walletVaultSpend(args []string) error {
	fs := flag.NewFlagSet("wallet vault spend", flag.ContinueOnError)
	credPath := fs.String("credential", "", "Path to agent's self-custodied .cred.json")
	identityOverride := fs.String("identity", "", "Optional override path to agent.identity.json")
	vaultID := fs.String("vault", "", "Target 2-of-2 vault ID")
	destAddr := fs.String("to", "", "Destination BSV P2PKH address")
	sats := fs.Uint64("sats", 0, "Spend amount in satoshis")
	feeSats := fs.Uint64("fee", 0, "Optional miner fee in satoshis (default 250)")
	serverOverride := fs.String("server", "", "Judge server URL")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*credPath) == "" || strings.TrimSpace(*vaultID) == "" || strings.TrimSpace(*destAddr) == "" || *sats == 0 {
		return errors.New("usage: nektar wallet vault spend -credential <agent.cred.json> -vault <id> -to <bsvAddr> -sats <n>")
	}
	ctx := context.Background()
	bundle, pw, err := loadAgentCredential(ctx, *credPath, *identityOverride)
	if err != nil {
		return err
	}
	idPath := firstNonEmptyStr(*identityOverride, bundle.IdentityPath)
	if !filepath.IsAbs(idPath) {
		idPath = filepath.Join(filepath.Dir(*credPath), filepath.Clean(idPath))
	}
	targetServer := firstNonEmptyStr(*serverOverride, bundle.ServerURL)
	if targetServer == "" {
		if info, ok := detectDaemon("", ""); ok && info != nil {
			targetServer = info.URL
		}
	}
	if targetServer == "" {
		return errors.New("wallet vault spend requires -server <url> or serverUrl in credential bundle")
	}

	hc := &http.Client{Timeout: 60 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	baseURL := strings.TrimRight(targetServer, "/")
	vid := strings.TrimSpace(*vaultID)

	propRaw, err := postVaultBRC104JSON(ctx, af, fmt.Sprintf("%s/v1/vaults/%s/propose", baseURL, vid), map[string]any{
		"destAddress": strings.TrimSpace(*destAddr),
		"amountSats":  *sats,
		"feeSats":     *feeSats,
	})
	if err != nil {
		return fmt.Errorf("vault propose failed: %w", err)
	}
	var prop judge.VaultSpendProposal
	if err := json.Unmarshal(propRaw, &prop); err != nil {
		return fmt.Errorf("decode vault proposal: %w", err)
	}
	sh32, err := hex.DecodeString(prop.SighashHex)
	if err != nil {
		return fmt.Errorf("decode proposal sighash: %w", err)
	}
	agentSig, _, err := wallet.SignAgentIdentitySighash(idPath, sh32)
	if err != nil {
		return err
	}
	cosignRaw, err := postVaultBRC104JSON(ctx, af, fmt.Sprintf("%s/v1/vaults/%s/cosign", baseURL, vid), map[string]any{
		"vaultId":       prop.VaultID,
		"unsignedTxHex": prop.UnsignedTxHex,
		"agentSigHex":   hex.EncodeToString(agentSig),
		"keyRing":       bundle.KeyRing,
	})
	if err != nil {
		return fmt.Errorf("vault cosign failed: %w", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(cosignRaw, &parsed); err != nil {
		return err
	}
	return printPrettyJSON(parsed)
}

func parseCLIAllowDestination(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "p2pkh:") || strings.HasPrefix(s, "script:") {
		if err := spendpolicy.ValidateCanonicalDestString(s); err != nil {
			return "", err
		}
		return s, nil
	}
	addr, err := script.NewAddressFromString(s)
	if err != nil || addr == nil || len(addr.PublicKeyHash) != 20 {
		return "", fmt.Errorf("destination %q must be a BSV P2PKH address, p2pkh:<40hex>, or script:<64hex>", s)
	}
	lock, err := contracts.P2PKHLockingScript(addr.PublicKeyHash)
	if err != nil {
		return "", err
	}
	dest, _, err := spendpolicy.CanonicalDestination(lock.Bytes())
	return dest, err
}

func walletVaultPolicySign(args []string) error {
	fs := flag.NewFlagSet("wallet vault policy-sign", flag.ContinueOnError)
	origin := fs.String("origin", "", "Pinned agent identity pubkey hex (origin_token)")
	accountID := fs.Int64("account", 1, "Isolated BRC-181 account_id (>= 0)")
	perTx := fs.Int64("per-tx", 5000, "Per-transaction payout cap in satoshis")
	periodCap := fs.Int64("period", 25000, "Rolling-period cap (payout+fee) in satoshis")
	periodWin := fs.Int64("period-window", 3600, "Rolling period width in seconds (>= 1)")
	totalBudget := fs.Int64("total", 100000, "Lifetime hard-stop budget (payout+fee) in satoshis")
	maxFee := fs.Int64("max-fee", 500, "Maximum miner fee per tx in satoshis")
	rateLimit := fs.Int64("rate-limit", 60, "Max actions per rate window")
	rateWin := fs.Int64("rate-window", 60, "Rate window width in seconds (>= 1)")
	burst := fs.Int64("burst", 3, "Burst circuit breaker (max actions/sec; 0 disables)")
	escalatePerTx := fs.Bool("escalate-over-per-tx", false, "Hold spends over per_tx_cap for attended operator approval (BRC-181 §5.2)")
	escalateOffAllow := fs.Bool("escalate-off-allowlist", false, "Hold spends to off-allowlist destinations for attended operator approval")
	allowCSV := fs.String("allow", "", "Comma-separated allowlisted destinations (BSV address, p2pkh:..., or script:...)")
	purpose := fs.String("purpose", "nektar vault autonomous spend policy", "Human-readable audit purpose")
	outFile := fs.String("o", "", "Optional output file path for signed BRC-181 envelope JSON")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*origin) == "" {
		return errors.New("usage: nektar wallet vault policy-sign -origin <agentPubHex> -allow <addr,...> [caps]")
	}
	var allow []string
	for item := range strings.SplitSeq(*allowCSV, ",") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		dest, err := parseCLIAllowDestination(item)
		if err != nil {
			return err
		}
		allow = append(allow, dest)
	}
	var nonceBytes [8]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return err
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		return fmt.Errorf("nektar daemon is already running at %s (pid %d); stop it with `nektar down` before running `policy-sign`", info.URL, info.PID)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	env, err := rt.mem.SignBRC181Policy(ctx, spendpolicy.PolicyRecord{
		Type:                 spendpolicy.PolicyType,
		OriginToken:          strings.ToLower(strings.TrimSpace(*origin)),
		AccountID:            *accountID,
		IssuedAt:             time.Now().Unix(),
		Nonce:                hex.EncodeToString(nonceBytes[:]),
		PerTxCap:             *perTx,
		PeriodCap:            *periodCap,
		MaxFee:               *maxFee,
		PeriodWindowS:        *periodWin,
		TotalBudget:          *totalBudget,
		DestAllowlist:        allow,
		RateLimit:            *rateLimit,
		RateWindowS:          *rateWin,
		Purpose:              *purpose,
		CBBurstPerS:          *burst,
		EscalateOverPerTx:    *escalatePerTx,
		EscalateOffAllowlist: *escalateOffAllow,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(*outFile) != "" {
		raw, err := json.MarshalIndent(env, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Clean(*outFile), raw, 0o600); err != nil { // #nosec G703 -- explicit CLI output path
			return err
		}
	}
	return printPrettyJSON(env)
}

func walletVaultPolicyAttach(args []string) error {
	fs := flag.NewFlagSet("wallet vault policy-attach", flag.ContinueOnError)
	vaultID := fs.String("vault", "", "Target vault ID")
	policyFile := fs.String("policy", "", "Path to signed BRC-181 PolicyRecord JSON file")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*vaultID) == "" || strings.TrimSpace(*policyFile) == "" {
		return errors.New("usage: nektar wallet vault policy-attach -vault <id> -policy <policy.json>")
	}
	raw, err := os.ReadFile(filepath.Clean(*policyFile)) // #nosec G304,G703 -- explicit CLI policy path
	if err != nil {
		return err
	}
	env, err := spendpolicy.ParseSignedEnvelopeJSON(raw)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/vaults/"+url.PathEscape(*vaultID)+"/policy", env)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	rec, err := rt.mem.AttachVaultSpendPolicy(ctx, *vaultID, env)
	if err != nil {
		return err
	}
	return printPrettyJSON(rec)
}

func walletVaultFreeze(args []string, freeze bool) error {
	name := "wallet vault freeze"
	if !freeze {
		name = "wallet vault unfreeze"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	vaultID := fs.String("vault", "", "Target vault ID")
	reason := fs.String("reason", "operator emergency freeze", "Freeze reason")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*vaultID) == "" {
		return fmt.Errorf("usage: nektar %s -vault <id>", name)
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		action := "unfreeze"
		body := map[string]any{}
		if freeze {
			action = "freeze"
			body["reason"] = *reason
		}
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/vaults/"+url.PathEscape(*vaultID)+"/"+action, body)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	if freeze {
		snap, err := rt.mem.FreezeVaultSpendPolicy(ctx, *vaultID, *reason)
		if err != nil {
			return err
		}
		return printPrettyJSON(snap)
	}
	snap, err := rt.mem.UnfreezeVaultSpendPolicy(ctx, *vaultID)
	if err != nil {
		return err
	}
	return printPrettyJSON(snap)
}

func walletVaultEscalations(args []string) error {
	fs := flag.NewFlagSet("wallet vault escalations", flag.ContinueOnError)
	status := fs.String("status", "pending", "Filter status (pending|approved_executed|approved_rejected_on_reentry|denied|uncertain|expired or empty for all)")
	vaultID := fs.String("vault", "", "Optional vault ID filter")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		q := url.Values{}
		if strings.TrimSpace(*status) != "" {
			q.Set("status", strings.TrimSpace(*status))
		}
		if strings.TrimSpace(*vaultID) != "" {
			q.Set("vaultId", strings.TrimSpace(*vaultID))
		}
		apiPath := "/v1/escalations"
		if enc := q.Encode(); enc != "" {
			apiPath += "?" + enc
		}
		out, err := callLiveAPIWithContext(ctx, info, http.MethodGet, apiPath, nil)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	items, err := rt.mem.ListBRC181Escalations(*status, *vaultID, 50)
	if err != nil {
		return err
	}
	return printPrettyJSON(map[string]any{"count": len(items), "escalations": items})
}

func walletVaultDecide(args []string) error {
	fs := flag.NewFlagSet("wallet vault decide", flag.ContinueOnError)
	id := fs.String("id", "", "Escalation ID (esc-...)")
	approve := fs.Bool("approve", false, "Approve and re-enter BRC-181 pipeline at Check 1")
	deny := fs.Bool("deny", false, "Explicitly decline (emits BRC-326 permission-denied)")
	note := fs.String("note", "", "Optional operator audit note")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*id) == "" || (*approve == *deny) {
		return errors.New("usage: nektar wallet vault decide -id <escId> (-approve | -deny) [-note <text>]")
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/escalations/"+url.PathEscape(*id)+"/decide", map[string]any{
			"approve": *approve,
			"note":    *note,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.DecideBRC181Escalation(ctx, *id, *approve, *note)
	if err != nil {
		return err
	}
	return printPrettyJSON(res)
}

func walletVaultReconcile(args []string) error {
	fs := flag.NewFlagSet("wallet vault reconcile", flag.ContinueOnError)
	vaultID := fs.String("vault", "", "Target vault ID")
	seq := fs.Uint64("seq", 0, "Uncertain reservation sequence number")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*vaultID) == "" {
		return errors.New("usage: nektar wallet vault reconcile -vault <id> -seq <n>")
	}
	ctx := context.Background()
	if info, ok := detectDaemon(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir)); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, fmt.Sprintf("/v1/vaults/%s/reconcile/%d", url.PathEscape(*vaultID), *seq), map[string]any{})
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.ReconcileVaultReservation(ctx, *vaultID, *seq, nil)
	if err != nil {
		return err
	}
	return printPrettyJSON(res)
}
