package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func resolveLocalHarnessGatePathsForHome(homeOverride, harness string) (idPath, credPath string) {
	norm := strings.ToLower(strings.TrimSpace(harness))
	if norm == "" || norm == "auto" {
		return resolveLocalGateIdentityAndCredPathsForHome(homeOverride)
	}
	base := localGateAgentBaseName + "-" + norm
	dir := resolveLocalCredsDirForHome(homeOverride)
	if dir == "" {
		return defaultOutOfWorkspaceCredPath(base + ".identity"), defaultOutOfWorkspaceCredPath(base)
	}
	return filepath.Join(dir, base+".identity.json"), filepath.Join(dir, base+".cred.json")
}

func resolveDefaultGateCredentialPath(harness string) string {
	if harness != "" && harness != "auto" {
		if _, hCred := resolveLocalHarnessGatePathsForHome("", harness); hCred != "" {
			if _, err := os.Stat(hCred); err == nil {
				return hCred
			}
		}
	}
	if _, protectCred := resolveLocalGateIdentityAndCredPaths(); protectCred != "" {
		if _, statErr := os.Stat(protectCred); statErr == nil {
			return protectCred
		}
	}
	return defaultOutOfWorkspaceCredPath("agent")
}

func resolveHarnessOrFallbackCredPath(fallbackCredPath, harness string) string {
	norm := strings.ToLower(strings.TrimSpace(harness))
	if norm == "" || norm == "auto" || strings.TrimSpace(fallbackCredPath) == "" {
		return fallbackCredPath
	}
	cand := filepath.Join(filepath.Dir(fallbackCredPath), localGateAgentBaseName+"-"+norm+".cred.json")
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	return fallbackCredPath
}

type harnessCredProvisionSpec struct {
	inProcMem                        *judge.Service
	info                             *server.DaemonInfo
	homeOverride, effNet, serverURL, shard string
}

func provisionPerHarnessGateCreds(ctx context.Context, spec harnessCredProvisionSpec) {
	grant := lattice.KeyRingGrantRequest{
		Shard: spec.shard, MinEpoch: 1, MaxEpoch: defaultReconcileEpochHorizon,
		AllowedTiers: []int{0, 25}, AllowedDomains: []string{"general", "default"},
	}
	for _, h := range []string{"claude", "cursor", "codex", "gemini", "antigravity", "hermes"} {
		mintSingleHarnessGateCred(ctx, spec, h, grant)
	}
}

func mintSingleHarnessGateCred(ctx context.Context, spec harnessCredProvisionSpec, h string, grant lattice.KeyRingGrantRequest) {
	hID, hCred := resolveLocalHarnessGatePathsForHome(spec.homeOverride, h)
	hPub, err := ensureLocalGateIdentity(hID, spec.effNet == "main")
	if err != nil || hPub == "" {
		return
	}
	lbl := strings.ToUpper(h[:1]) + h[1:] + " Rules"
	hKR := issueHarnessKeyRingForCred(ctx, spec, h, lbl, hPub, grant)
	if hKR == nil {
		return
	}
	absHID, _ := filepath.Abs(hID)
	b := &AgentCredentialBundle{
		Version: 1, ServerURL: spec.serverURL, Shard: spec.shard, IssuerPubHex: hKR.IssuerPubHex,
		PrincipalPubHex: hPub, ClearanceRoot: hKR.ClearanceRoot, IdentityPath: absHID, KeyRing: hKR,
	}
	if writeCredentialBundleAtomic(hCred, b) == nil {
		_ = sysutil.HardenSecretFileACL(hCred)
	}
}

func issueHarnessKeyRingForCred(
	ctx context.Context,
	spec harnessCredProvisionSpec,
	harness, label, pubHex string,
	grant lattice.KeyRingGrantRequest,
) *lattice.KeyRing {
	if spec.inProcMem != nil {
		issued, err := spec.inProcMem.IssueKeyRing(ctx, lattice.KeyRingRequest{PrincipalPubHex: pubHex, Grants: []lattice.KeyRingGrantRequest{grant}})
		if err != nil || issued == nil {
			return nil
		}
		if _, err := spec.inProcMem.SaveAccessPass(judge.AccessPassRecord{
			Label: label, Harness: harness, Shard: spec.shard, RecipientPubHex: pubHex,
			Tiers: grant.AllowedTiers, Domains: grant.AllowedDomains, MinEpoch: grant.MinEpoch, MaxEpoch: grant.MaxEpoch,
			ClearanceRoot: issued.ClearanceRoot, IssuedAt: issued.Scope.IssuedAt, Status: "active",
		}); err != nil {
			return nil
		}
		return issued
	}
	if spec.info == nil {
		return nil
	}
	var krResp struct{ *lattice.KeyRing }
	if err := callLiveAPIInto(ctx, spec.info, http.MethodPost, "/v1/clearances", map[string]any{
		"label": label, "harness": harness, "principalPubHex": pubHex, "grants": []lattice.KeyRingGrantRequest{grant},
	}, &krResp); err != nil {
		return nil
	}
	return krResp.KeyRing
}
