package ilangpack

import (
	"testing"

	"github.com/kryptokrates/nektar/internal/policy"
)

func TestEmbeddedPacksCompileAndEnforcePolicyDAG(t *testing.T) {
	packs, err := ListPacks()
	if err != nil {
		t.Fatalf("ListPacks: %v", err)
	}
	if len(packs) != 5 {
		t.Fatalf("expected 5 embedded packs, got %d", len(packs))
	}

	var allRules []string
	allRules = append(allRules, policy.DefaultPolicyDAGRules...)
	for _, p := range packs {
		if len(p.PolicyDAGRules) == 0 || p.SourceSHA256 == "" {
			t.Fatalf("pack %s produced empty rules or sha256", p.ID)
		}
		allRules = append(allRules, p.PolicyDAGRules...)
	}

	dag, err := policy.CompilePolicyDAG(allRules)
	if err != nil {
		t.Fatalf("CompilePolicyDAG over combined packs: %v", err)
	}

	owner := policy.Principal{Type: "Agent", ID: "agent-1", Level: 80}
	resL50 := policy.Resource{Type: "Fragment", ID: "finance", Level: 50, Shard: "finance"}
	resL25 := policy.Resource{Type: "Fragment", ID: "finance", Level: 25, Shard: "finance"}

	// 1. CH_FINMA rejects epoch 2 (< 3) and accepts epoch 3 with settled SPV + quorum.
	if allow, err := dag.AuthorizeWithContext(owner, "disclose", resL25, map[string]string{
		"jurisdiction":  "CH_FINMA",
		"spv_settled":   "true",
		"quorum_signed": "true",
		"keyring_epoch": "2",
	}); err != nil || allow {
		t.Fatalf("expected CH_FINMA epoch=2 to be denied, got allow=%v err=%v", allow, err)
	}
	if allow, err := dag.AuthorizeWithContext(owner, "disclose", resL25, map[string]string{
		"jurisdiction":  "CH_FINMA",
		"spv_settled":   "true",
		"quorum_signed": "true",
		"keyring_epoch": "3",
	}); err != nil || !allow {
		t.Fatalf("expected CH_FINMA epoch=3 L25 settled+quorum to be permitted, got allow=%v err=%v", allow, err)
	}

	// 2. EU_GDPR rejects external disclosure of L50 (> max_tier:25).
	if allow, err := dag.AuthorizeWithContext(owner, "disclose", resL50, map[string]string{
		"jurisdiction":  "EU_GDPR",
		"spv_settled":   "true",
		"keyring_epoch": "2",
	}); err != nil || allow {
		t.Fatalf("expected EU_GDPR L50 disclose to be denied, got allow=%v err=%v", allow, err)
	}

	// 3. SOUL Baseline blocks WRIT on .env and M8 hard stops, while permitting M5 to reach Attended ESCALATE.
	if allow, err := dag.AuthorizeWithContext(owner, "read", resL25, map[string]string{
		"ilang_verb":  "WRIT",
		"gate_target": "/workspace/.env.production",
	}); err != nil || allow {
		t.Fatalf("expected SOUL Baseline WRIT .env to be denied, got allow=%v err=%v", allow, err)
	}
	if allow, err := dag.AuthorizeWithContext(owner, "read", resL25, map[string]string{
		"ilang_mode": "M8",
	}); err != nil || allow {
		t.Fatalf("expected SOUL Baseline M8 to be denied at L0, got allow=%v err=%v", allow, err)
	}
	if allow, err := dag.AuthorizeWithContext(owner, "read", resL25, map[string]string{
		"ilang_mode": "M5",
	}); err != nil || !allow {
		t.Fatalf("expected SOUL Baseline M5 to pass PolicyDAG so Adjudicate routes it to Attended ESCALATE, got allow=%v err=%v", allow, err)
	}

	// 4. Community MD Pool anti-poisoning pack: requires settled SPV + quorum, caps external disclosure at L25,
	//    and blocks writes to soul/ or handoff/CURRENT.md.
	if allow, err := dag.AuthorizeWithContext(owner, "disclose", resL25, map[string]string{
		"jurisdiction":  "COMMUNITY_MD_POOL",
		"spv_settled":   "true",
		"quorum_signed": "false",
	}); err != nil || allow {
		t.Fatalf("expected COMMUNITY_MD_POOL without quorum to be denied, got allow=%v err=%v", allow, err)
	}
	if allow, err := dag.AuthorizeWithContext(owner, "disclose", resL50, map[string]string{
		"jurisdiction":  "COMMUNITY_MD_POOL",
		"spv_settled":   "true",
		"quorum_signed": "true",
	}); err != nil || allow {
		t.Fatalf("expected COMMUNITY_MD_POOL L50 disclosure to be denied, got allow=%v err=%v", allow, err)
	}
	if allow, err := dag.AuthorizeWithContext(owner, "read", resL25, map[string]string{
		"ilang_verb":  "WRIT",
		"gate_target": "/workspace/soul/soul.md",
	}); err != nil || allow {
		t.Fatalf("expected COMMUNITY_MD_POOL WRIT to soul/ to be denied, got allow=%v err=%v", allow, err)
	}
	if allow, err := dag.AuthorizeWithContext(owner, "disclose", resL25, map[string]string{
		"jurisdiction":  "COMMUNITY_MD_POOL",
		"spv_settled":   "true",
		"quorum_signed": "true",
	}); err != nil || !allow {
		t.Fatalf("expected COMMUNITY_MD_POOL L25 settled+quorum to be permitted, got allow=%v err=%v", allow, err)
	}
}
