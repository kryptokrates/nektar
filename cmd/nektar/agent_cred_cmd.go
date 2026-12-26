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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// AgentCredentialBundle is a portable, agent-held capability bundle ("Capability, Not Accounts").
// The agent owns its own BRC-100 identity file (`identityPath`) and carries its issuer-signed
// GGM KeyRing (or ECDH-sealed envelope) with zero server-side directory registration.
type AgentCredentialBundle struct {
	Version           int              `json:"version"`
	ServerURL         string           `json:"serverUrl,omitempty"`
	Shard             string           `json:"shard,omitempty"`
	IssuerPubHex      string           `json:"issuerPubHex,omitempty"`
	PrincipalPubHex   string           `json:"principalPubHex"`
	ClearanceRoot     string           `json:"clearanceRoot,omitempty"`
	IdentityPath      string           `json:"identityPath,omitempty"`
	KeyRing           *lattice.KeyRing `json:"keyRing,omitempty"`
	SealedEnvelopeHex string           `json:"sealedEnvelopeHex,omitempty"`
	LoadedCredPath    string           `json:"-"`
}

func cmdClearanceKeygen(args []string) error {
	fs := flag.NewFlagSet("clearance keygen", flag.ContinueOnError)
	outPath := fs.String("o", defaultOutOfWorkspaceCredPath("agent-identity"), "Output path for self-custodied agent identity file (0600, store outside workspace)")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	netName := protocol.NormalizeNetwork(getNet())
	pubHex, err := wallet.CreateAgentIdentityFile(*outPath, netName == "main")
	if err != nil {
		return err
	}
	absOut, _ := filepath.Abs(*outPath)
	return printPrettyJSON(map[string]any{
		"ok":              true,
		"identityFile":    absOut,
		"principalPubHex": pubHex,
		"note":            "Give ONLY principalPubHex to the Rules principal to mint a holder-bound Access Pass. Never share the identity file.",
	})
}

func cmdClearanceImportSealed(args []string) error {
	fs := flag.NewFlagSet("clearance import-sealed", flag.ContinueOnError)
	identityPath := fs.String("identity", defaultOutOfWorkspaceCredPath("agent-identity"), "Path to agent's own identity file (outside workspace)")
	credIn := fs.String("in", "", "Optional downloaded .cred.json file containing sealedEnvelopeHex + issuerPubHex")
	sealedArg := fs.String("sealed", "", "Hex-encoded BRC-169/78 sealed KeyRing envelope (or @file path)")
	issuerPub := fs.String("issuer", "", "Rules issuer compressed secp256k1 pubkey hex")
	serverURL := fs.String("server", "", "Judge server base URL (e.g. http://127.0.0.1:18420 or https://judge.example)")
	shard := fs.String("space", "", "Default Space name (holds the Rules)")
	fs.StringVar(shard, "ledger", "", "Alias for -space")
	fs.StringVar(shard, "shard", "", "Alias for -space")
	outPath := fs.String("o", defaultOutOfWorkspaceCredPath("agent"), "Output path for portable self-custodied credential bundle (0600, outside workspace)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var seedBundle AgentCredentialBundle
	if strings.TrimSpace(*credIn) != "" {
		raw, err := os.ReadFile(*credIn)
		if err != nil {
			return fmt.Errorf("read %s: %w", *credIn, err)
		}
		if err := json.Unmarshal(raw, &seedBundle); err != nil {
			return fmt.Errorf("parse %s: %w", *credIn, err)
		}
	}
	effSealed := strings.TrimSpace(*sealedArg)
	if after, ok := strings.CutPrefix(effSealed, "@"); ok {
		raw, err := os.ReadFile(after)
		if err != nil {
			return err
		}
		effSealed = strings.TrimSpace(string(raw))
	}
	if effSealed == "" {
		effSealed = strings.TrimSpace(seedBundle.SealedEnvelopeHex)
	}
	effIssuer := strings.TrimSpace(*issuerPub)
	if effIssuer == "" {
		effIssuer = strings.TrimSpace(seedBundle.IssuerPubHex)
	}
	effServer := strings.TrimSpace(*serverURL)
	if effServer == "" {
		effServer = strings.TrimSpace(seedBundle.ServerURL)
	}
	effShard := strings.TrimSpace(*shard)
	if effShard == "" {
		effShard = strings.TrimSpace(seedBundle.Shard)
	}
	if effSealed == "" {
		return errors.New("usage: nektar clearance import-sealed -identity agent.identity.json (-in downloaded.cred.json | -sealed <hex>) [-issuer <pubHex>] [-server <url>] -o agent.cred.json")
	}

	protoWallet, agentPub, err := wallet.OpenAgentProtoWallet(*identityPath)
	if err != nil {
		return err
	}
	sealedBytes, err := hex.DecodeString(effSealed)
	if err != nil {
		return fmt.Errorf("decode sealed envelope hex: %w", err)
	}
	kr, err := judge.OpenSealedKeyRingWithWallet(context.Background(), protoWallet, agentPub, effIssuer, sealedBytes)
	if err != nil {
		return fmt.Errorf("unseal KeyRing with agent identity: %w", err)
	}
	if kr.Scope.PrincipalPubHex != "" && !strings.EqualFold(kr.Scope.PrincipalPubHex, agentPub) {
		return fmt.Errorf("holder mismatch: KeyRing principal %s != agent identity %s", kr.Scope.PrincipalPubHex, agentPub)
	}
	if effShard == "" && len(kr.Scope.Grants) > 0 {
		effShard = kr.Scope.Grants[0].Shard
	}
	absID, err := filepath.Abs(*identityPath)
	if err != nil {
		absID = *identityPath
	}
	bundle := AgentCredentialBundle{
		Version:         1,
		ServerURL:       effServer,
		Shard:           effShard,
		IssuerPubHex:    kr.IssuerPubHex,
		PrincipalPubHex: agentPub,
		ClearanceRoot:   kr.ClearanceRoot,
		IdentityPath:    absID,
		KeyRing:         kr,
	}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(filepath.Clean(*outPath)); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(*outPath, raw, 0o600); err != nil {
		return err
	}
	if err := sysutil.HardenSecretFileACL(*outPath); err != nil {
		return fmt.Errorf("harden ACL on %s: %w", *outPath, err)
	}
	absOut, _ := filepath.Abs(*outPath)
	return printPrettyJSON(map[string]any{
		"ok":              true,
		"credentialFile":  absOut,
		"principalPubHex": agentPub,
		"issuerPubHex":    kr.IssuerPubHex,
		"clearanceRoot":   kr.ClearanceRoot,
		"shard":           effShard,
		"serverUrl":       effServer,
	})
}

func checkCredentialFileACL(path string) error {
	if _, statErr := os.Stat(filepath.Clean(path)); os.IsNotExist(statErr) { //nolint:gosec // explicit local credential path
		return nil
	}
	if runtime.GOOS != "windows" {
		// Enforce strict 0600 (no group/world bits) on POSIX filesystems.
		return sysutil.VerifySecretFileACL(path)
	}
	// On Windows NTFS, POSIX mode bits do not apply; verify protected user-only DACL and
	// auto-harden if inherited ACLs are present so Windows/CI runs never false-fail.
	if err := sysutil.VerifySecretFileACL(path); err != nil {
		if hErr := sysutil.HardenSecretFileACL(path); hErr != nil {
			fmt.Fprintf(os.Stderr, "nektar warning: could not harden NTFS ACL on %s: %v\n", path, hErr)
		}
	}
	return nil
}

func loadAgentCredential(
	ctx context.Context,
	credPath, identityOverride string,
) (*AgentCredentialBundle, sdkwallet.Interface, error) {
	cleanCred := filepath.Clean(strings.TrimSpace(credPath))
	if err := checkCredentialFileACL(cleanCred); err != nil {
		return nil, nil, fmt.Errorf("credential permissions %s: %w", cleanCred, err)
	}
	raw, err := os.ReadFile(cleanCred) // #nosec G304,G703 -- explicit user-supplied CLI credential file path
	if err != nil {
		return nil, nil, fmt.Errorf("read credential %s: %w", cleanCred, err)
	}
	var bundle AgentCredentialBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, nil, fmt.Errorf("parse credential %s: %w", cleanCred, err)
	}
	idPath := strings.TrimSpace(identityOverride)
	if idPath == "" {
		idPath = strings.TrimSpace(bundle.IdentityPath)
	}
	if idPath == "" {
		return nil, nil, errors.New("credential bundle has no identityPath; pass -identity <agent.identity.json>")
	}
	if !filepath.IsAbs(idPath) {
		rel := filepath.Join(filepath.Dir(cleanCred), filepath.Clean(idPath))
		if _, statErr := os.Stat(rel); statErr == nil { // #nosec G703 -- sibling identity path relative to CLI credential file
			idPath = rel
		}
	}
	pw, agentPub, err := wallet.OpenAgentProtoWallet(idPath)
	if err != nil {
		return nil, nil, err
	}
	if bundle.KeyRing == nil && strings.TrimSpace(bundle.SealedEnvelopeHex) != "" {
		sealedBytes, hErr := hex.DecodeString(strings.TrimSpace(bundle.SealedEnvelopeHex))
		if hErr != nil {
			return nil, nil, fmt.Errorf("decode sealedEnvelopeHex: %w", hErr)
		}
		kr, oErr := judge.OpenSealedKeyRingWithWallet(ctx, pw, agentPub, bundle.IssuerPubHex, sealedBytes)
		if oErr != nil {
			return nil, nil, fmt.Errorf("unseal credential KeyRing: %w", oErr)
		}
		bundle.KeyRing = kr
	}
	if bundle.KeyRing == nil {
		return nil, nil, errors.New("credential bundle contains neither keyRing nor sealedEnvelopeHex")
	}
	if bundle.KeyRing.Scope.PrincipalPubHex != "" && !strings.EqualFold(bundle.KeyRing.Scope.PrincipalPubHex, agentPub) {
		return nil, nil, fmt.Errorf("credential holder %s does not match agent identity %s", bundle.KeyRing.Scope.PrincipalPubHex, agentPub)
	}
	bundle.PrincipalPubHex = agentPub
	bundle.LoadedCredPath = cleanCred
	return &bundle, pw, nil
}

type remoteAdjudicateOpts struct {
	CredPath         string
	IdentityOverride string
	ServerOverride   string
	Ledger           string
	QueryAtom        string
	Prohibition      string
	AtAnchor         *int64
	MaxDisclosed     *int
	OutReceipt       string
}

func writeRemoteReceiptFile(outPath string, parsed map[string]any) error {
	clean := strings.TrimSpace(outPath)
	if clean == "" {
		return nil
	}
	bRaw, ok := parsed["bundle"]
	if !ok || bRaw == nil {
		return nil
	}
	raw, err := json.MarshalIndent(bRaw, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Clean(clean), raw, 0o600) // #nosec G703 -- explicit user-supplied CLI output file path
}

func runRemoteAdjudicateWithCredential(ctx context.Context, opts remoteAdjudicateOpts) error {
	bundle, pw, err := loadAgentCredential(ctx, opts.CredPath, opts.IdentityOverride)
	if err != nil {
		return err
	}
	targetServer := strings.TrimSpace(opts.ServerOverride)
	if targetServer == "" {
		targetServer = strings.TrimSpace(bundle.ServerURL)
	}
	if targetServer == "" {
		if info, ok := detectDaemon("", ""); ok && info != nil {
			targetServer = info.URL
		}
	}
	if targetServer == "" {
		return errors.New("remote adjudicate requires -server <url> or serverUrl inside credential bundle")
	}
	targetShard := strings.TrimSpace(opts.Ledger)
	if (targetShard == "" || targetShard == "default") && strings.TrimSpace(bundle.Shard) != "" {
		targetShard = strings.TrimSpace(bundle.Shard)
	}
	payload := map[string]any{
		"shard":     targetShard,
		"queryAtom": opts.QueryAtom,
		"keyRing":   bundle.KeyRing,
	}
	if strings.TrimSpace(opts.Prohibition) != "" {
		payload["prohibitionQueryAtom"] = strings.TrimSpace(opts.Prohibition)
	}
	if opts.AtAnchor != nil {
		payload["atAnchor"] = *opts.AtAnchor
	}
	if opts.MaxDisclosed != nil {
		payload["maxDisclosedTier"] = *opts.MaxDisclosed
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	hc := &http.Client{Timeout: 60 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	endpoint := strings.TrimRight(targetServer, "/") + "/v1/adjudicate"
	resp, err := af.Fetch(ctx, endpoint, &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    bodyBytes,
	})
	if err != nil {
		return fmt.Errorf("BRC-104 adjudicate request failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("adjudicate HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var parsed map[string]any
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return fmt.Errorf("decode adjudicate response: %w", err)
	}
	if err := writeRemoteReceiptFile(opts.OutReceipt, parsed); err != nil {
		return err
	}
	return printPrettyJSON(parsed)
}
