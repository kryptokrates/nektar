package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
)

const defaultReconcileEpochHorizon uint64 = 10000

// reconcileLocalAgentCredentialsOnBoot keeps operator-owned local loopback agent credentials
// (`~/.config/nektar/creds/*.cred.json`, e.g. Hermes's `hermes.cred.json`) aligned with the
// active daemon's signing key across epoch rotations or stale test-shard leftovers — strictly preserving the original holder,
// allowedTiers, and allowedDomains (zero privilege escalation) and never touching remote creds.
func reconcileLocalAgentCredentialsOnBoot(ctx context.Context, rt *runtimeBundle, opts serveOptions, listenURL string) {
	if rt == nil || rt.mem == nil || rt.mem.Chain() == nil {
		return
	}
	if opts.ephemeral || rt.mem.Chain().Network() == "memory" ||
		os.Getenv("NEKTAR_ISOLATED_DAEMON") == "1" || os.Getenv("NEKTAR_NO_CRED_RECONCILE") == "1" {
		return
	}
	if isTempDirPath(rt.dataDir) {
		return
	}
	credsDir := resolveLocalCredsDir()
	if credsDir == "" {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	hermesLedger := readConfiguredHermesLedger()
	n := reconcileLocalAgentCredentialsInDir(rCtx, rt.mem, credsDir, listenURL, hermesLedger)
	if n > 0 {
		log.Printf("reconciled %d local loopback agent credential(s) in %s", n, credsDir)
	}
}

func isTempDirPath(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	absTmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(absDir), strings.ToLower(absTmp))
}

func resolveLocalCredsDir() string {
	return resolveLocalCredsDirForHome("")
}

func resolveLocalCredsDirForHome(homeOverride string) string {
	if env := strings.TrimSpace(os.Getenv("NEKTAR_CREDS_DIR")); env != "" {
		return env
	}
	if h := strings.TrimSpace(homeOverride); h != "" {
		return filepath.Join(h, ".config", "nektar", "creds")
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".config", "nektar", "creds")
}

func readConfiguredHermesLedger() string {
	var cands []string
	if envHome := strings.TrimSpace(os.Getenv("HERMES_HOME")); envHome != "" {
		cands = append(cands, filepath.Join(envHome, "config.yaml"))
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		cands = append(cands, filepath.Join(localApp, "hermes", "config.yaml"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands, filepath.Join(home, ".hermes", "config.yaml"))
	}
	for _, p := range cands {
		raw, err := os.ReadFile(filepath.Clean(p)) //nolint:gosec // standard Hermes config.yaml locations
		if err != nil {
			continue
		}
		for _, ln := range strings.Split(string(raw), "\n") {
			trim := strings.TrimSpace(ln)
			if !strings.Contains(strings.ToLower(trim), "nektar") {
				continue
			}
			for _, marker := range []string{"-space ", "--space ", "-shard ", "--shard "} {
				if idx := strings.Index(trim, marker); idx >= 0 {
					rest := strings.TrimSpace(trim[idx+len(marker):])
					fields := strings.Fields(rest)
					if len(fields) > 0 {
						return strings.Trim(fields[0], `"'`)
					}
				}
			}
		}
	}
	return ""
}

func sameLoopbackOrigin(a, b string) bool {
	ua, errA := url.Parse(strings.TrimRight(strings.TrimSpace(a), "/"))
	ub, errB := url.Parse(strings.TrimRight(strings.TrimSpace(b), "/"))
	if errA != nil || errB != nil || ua.Host == "" || ub.Host == "" {
		return false
	}
	if !sysutil.IsLoopbackEndpointURL(a) || !sysutil.IsLoopbackEndpointURL(b) {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Port(), ub.Port())
}

func reconcileLocalAgentCredentialsInDir(
	ctx context.Context,
	mem *judge.Service,
	credsDir, listenURL, hermesLedgerHint string,
) int {
	if mem == nil || mem.Chain() == nil || !sysutil.IsLoopbackEndpointURL(listenURL) {
		return 0
	}
	signPub, err := mem.Chain().SigningPubKey(ctx)
	if err != nil || signPub == nil {
		return 0
	}
	activeIssuer := strings.ToLower(hex.EncodeToString(signPub.Compressed()))
	entries, err := os.ReadDir(credsDir)
	if err != nil {
		return 0
	}
	reconciled := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".cred.json") {
			continue
		}
		credPath := filepath.Join(credsDir, ent.Name())
		if reconcileSingleCredentialFile(ctx, mem, credPath, listenURL, activeIssuer, hermesLedgerHint) {
			reconciled++
		}
	}
	return reconciled
}

func reconcileSingleCredentialFile(
	ctx context.Context,
	mem *judge.Service,
	credPath, listenURL, activeIssuer, hermesLedgerHint string,
) bool {
	raw, err := os.ReadFile(filepath.Clean(credPath)) //nolint:gosec // scanned from operator credsDir
	if err != nil {
		return false
	}
	var bundle AgentCredentialBundle
	if json.Unmarshal(raw, &bundle) != nil || bundle.KeyRing == nil {
		return false
	}
	if !sameLoopbackOrigin(bundle.ServerURL, listenURL) {
		return false
	}
	principal := strings.TrimSpace(bundle.PrincipalPubHex)
	if principal == "" {
		principal = strings.TrimSpace(bundle.KeyRing.Scope.PrincipalPubHex)
	}
	if principal == "" || len(bundle.KeyRing.Scope.Grants) == 0 {
		return false
	}

	grants, targetShard, reason := planCredentialReconcileGrants(mem, credPath, &bundle, activeIssuer, hermesLedgerHint)
	if reason == "" {
		return false
	}
	kr, err := mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: principal,
		ExpiresAt:       bundle.KeyRing.Scope.ExpiresAt,
		Grants:          grants,
	})
	if err != nil {
		log.Printf("reconcile agent credential %s skipped: %v", filepath.Base(credPath), err)
		return false
	}
	oldIssuer := bundle.KeyRing.IssuerPubHex
	bundle.Shard = targetShard
	bundle.IssuerPubHex = kr.IssuerPubHex
	bundle.PrincipalPubHex = principal
	bundle.ClearanceRoot = kr.ClearanceRoot
	bundle.KeyRing = kr
	if err := writeCredentialBundleAtomic(credPath, &bundle); err != nil {
		log.Printf("reconcile agent credential %s write failed: %v", filepath.Base(credPath), err)
		return false
	}
	log.Printf("reconciled local agent credential %s (reason=%s, shard=%s, issuer=%.12s.. -> %.12s..)",
		filepath.Base(credPath), reason, targetShard, oldIssuer, kr.IssuerPubHex)
	return true
}

func planCredentialReconcileGrants(
	mem *judge.Service,
	credPath string,
	bundle *AgentCredentialBundle,
	activeIssuer, hermesLedgerHint string,
) ([]lattice.KeyRingGrantRequest, string, string) {
	var reasons []string
	if !strings.EqualFold(strings.TrimSpace(bundle.KeyRing.IssuerPubHex), activeIssuer) {
		reasons = append(reasons, "issuer_rotated")
	} else if lattice.VerifyKeyRingSignature(bundle.KeyRing, activeIssuer) != nil {
		// Auto-heal pre-cutover KeyRings whose CBOR ClearanceRoot changed after a schema upgrade.
		reasons = append(reasons, "keyring_invalid")
	}
	targetShard := strings.TrimSpace(bundle.Shard)
	if isHermesCredRealignNeeded(mem, credPath, targetShard, hermesLedgerHint) {
		targetShard = hermesLedgerHint
		reasons = append(reasons, "shard_realigned")
	}
	counterparties := make(map[string]string, len(bundle.KeyRing.Grants))
	for _, g := range bundle.KeyRing.Grants {
		counterparties[strings.TrimSpace(g.Scope.Shard)] = strings.TrimSpace(g.CounterpartyPub)
	}
	reqs := make([]lattice.KeyRingGrantRequest, 0, len(bundle.KeyRing.Scope.Grants))
	for _, g := range bundle.KeyRing.Scope.Grants {
		sh := strings.TrimSpace(g.Shard)
		if sh == "" {
			sh = "default"
		}
		if len(reasons) > 0 && reasons[len(reasons)-1] == "shard_realigned" && strings.EqualFold(sh, strings.TrimSpace(bundle.Shard)) {
			sh = targetShard
		}
		curEp := currentShardEpoch(mem, sh)
		minEp := g.MinEpoch
		if minEp == 0 {
			minEp = 1
		}
		maxEp := g.MaxEpoch
		if curEp > maxEp {
			reasons = append(reasons, "epoch_expired")
		}
		if maxEp < curEp+defaultReconcileEpochHorizon {
			maxEp = curEp + defaultReconcileEpochHorizon
		}
		reqs = append(reqs, lattice.KeyRingGrantRequest{
			Shard:           sh,
			MinEpoch:        minEp,
			MaxEpoch:        maxEp,
			AllowedTiers:    append([]int(nil), g.AllowedTiers...),
			AllowedDomains:  append([]string(nil), g.AllowedDomains...),
			CounterpartyPub: counterparties[strings.TrimSpace(g.Shard)],
		})
	}
	if len(reasons) == 0 {
		return nil, targetShard, ""
	}
	if targetShard == "" && len(reqs) > 0 {
		targetShard = reqs[0].Shard
	}
	return reqs, targetShard, strings.Join(reasons, "+")
}

func isHermesCredRealignNeeded(mem *judge.Service, credPath, credShard, hermesLedgerHint string) bool {
	if !strings.EqualFold(filepath.Base(credPath), "hermes.cred.json") {
		return false
	}
	hint := strings.TrimSpace(hermesLedgerHint)
	if hint == "" || strings.EqualFold(credShard, hint) {
		return false
	}
	return !shardHasLocalPolicyOrFacts(mem, credShard) && shardHasLocalPolicyOrFacts(mem, hint)
}

func shardHasLocalPolicyOrFacts(mem *judge.Service, shard string) bool {
	if mem == nil || strings.TrimSpace(shard) == "" {
		return false
	}
	st, err := mem.GetLawBookState(shard)
	if err != nil || st == nil {
		return false
	}
	// PolicyRoot is node-global, so only shard-local facts or rules prove the shard is populated.
	return st.FactCount > 0 || st.RuleCount > 0
}

func currentShardEpoch(mem *judge.Service, shard string) uint64 {
	if mem == nil || mem.Lattice() == nil {
		return 1
	}
	if ep := mem.Lattice().CurrentEpoch(shard); ep > 0 {
		return ep
	}
	return 1
}

func writeCredentialBundleAtomic(path string, bundle *AgentCredentialBundle) error {
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil { //nolint:gosec // operator-owned local creds dir
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
