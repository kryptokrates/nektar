package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/wallet"
)

func walletVault(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Println(`nektar wallet vault — Non-custodial 2-of-2 policy-cosigned BSV Spend Vaults

Subcommands:
  nektar wallet vault create -id <id> -ledger <shard> -agent-pub <66hex> -sats <n> [-automaton <id>] [-max-fee <n>]
  nektar wallet vault list [-ledger <shard>]
  nektar wallet vault spend -credential <agent.cred.json> -vault <id> -to <bsvAddr> -sats <n> [-fee <n>] [-server <url>]`)
		return nil
	}
	switch args[0] {
	case "create":
		return walletVaultCreate(args[1:])
	case "list":
		return walletVaultList(args[1:])
	case "spend":
		return walletVaultSpend(args[1:])
	default:
		return fmt.Errorf("unknown wallet vault subcommand %q (expected create|list|spend)", args[0])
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
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	rec, err := rt.mem.CreateSpendVault(ctx, memory.CreateSpendVaultInput{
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
	if resp.StatusCode != http.StatusOK {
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
	var prop memory.VaultSpendProposal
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
