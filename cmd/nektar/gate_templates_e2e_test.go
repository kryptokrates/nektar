package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func TestEightZeroLLMTemplatesBlockInSystemAndSpaceScopesWithASTAndRevocation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	credsDir := filepath.Join(tmp, "external-creds")
	idPath := filepath.Join(credsDir, "agent.identity.json")
	agentPub, err := wallet.CreateAgentIdentityFile(idPath, false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile: %v", err)
	}

	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmp, "judge")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })

	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	const projSpace = "project/nektar"
	for _, sh := range []string{"safety", projSpace} {
		if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
			Shard:  sh,
			Tier:   25,
			Domain: "general",
			Rules: []string{
				`allow_tool(P, C, T) :- req_tool(P, C, T), !forbid_tool(P, C, T).`,
			},
		}); err != nil {
			t.Fatalf("seed Working Memory allow_tool on %s: %v", sh, err)
		}
	}

	app, err := server.NewApp(mem, server.Config{
		OperatorPubKey: port.IdentityPubHex(),
		Discovery:      discovery.New(mem.Base(), nil, nil),
		ToolProfile:    "judge",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	kr, err := mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: agentPub,
		Grants: []lattice.KeyRingGrantRequest{
			{Shard: "safety", MinEpoch: 1, MaxEpoch: 20, AllowedTiers: []int{0, 25}, AllowedDomains: []string{"general"}},
			{Shard: projSpace, MinEpoch: 1, MaxEpoch: 20, AllowedTiers: []int{0, 25}, AllowedDomains: []string{"general"}},
		},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}

	writeCred := func(shard string) string {
		p := filepath.Join(credsDir, strings.ReplaceAll(shard, "/", "_")+".cred.json")
		raw, mErr := json.MarshalIndent(AgentCredentialBundle{
			Version:         1,
			ServerURL:       ts.URL,
			Shard:           shard,
			IssuerPubHex:    kr.IssuerPubHex,
			PrincipalPubHex: agentPub,
			ClearanceRoot:   kr.ClearanceRoot,
			IdentityPath:    idPath,
			KeyRing:         kr,
		}, "", "  ")
		if mErr != nil {
			t.Fatal(mErr)
		}
		if wErr := os.WriteFile(p, raw, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		return p
	}
	spaceCred := writeCred(projSpace)

	runGate := func(payload string) (bool, string) {
		var outBuf, errBuf bytes.Buffer
		gErr := runGatePreToolUse(
			[]string{"-client", "hermes", "-credential", spaceCred, "-space", projSpace, "-mode", "guardrail"},
			strings.NewReader(payload),
			&outBuf,
			&errBuf,
		)
		var resp struct {
			Action  string `json:"action"`
			Message string `json:"message"`
			Reason  string `json:"reason"`
			Receipt string `json:"receipt"`
		}
		_ = json.Unmarshal(outBuf.Bytes(), &resp)
		return gErr == nil && resp.Action == "allow", resp.Message + " " + resp.Reason + " " + resp.Receipt
	}

	// Verify all 6 PreToolUse gate templates across BOTH "space" and "system" scopes, including compound shell AST bypasses!
	for _, scope := range []string{"space", "system"} {
		shard := projSpace
		if scope == "system" {
			shard = "safety"
		}
		specs := []struct {
			tpl      string
			pat      string
			ilang    string
			blockRaw []string
			allowRaw string
		}{
			{
				tpl:   "forbid_cmd",
				pat:   "terraform destroy",
				ilang: `::BOUNDARY{id:NO_CMD_TF|never:tf_destroy|tool:shell|target_contains:terraform destroy|by:owner_confirmed|conf:confirmed}`,
				blockRaw: []string{
					`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"terraform destroy -auto-approve"}}`,
					`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"echo ok && terraform destroy"}}`,
				},
				allowRaw: `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"terraform plan"}}`,
			},
			{
				tpl:   "forbid_write",
				pat:   "migrations/001.sql",
				ilang: `::BOUNDARY{id:NO_WR_MIG|never:edit_mig|tool:file_write|target_contains:migrations/001.sql|by:owner_confirmed|conf:confirmed}`,
				blockRaw: []string{
					`{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":"db/migrations/001.sql"}}`,
					`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"echo DROP > db/migrations/001.sql"}}`,
				},
				allowRaw: `{"hook_event_name":"PreToolUse","tool_name":"Write","tool_input":{"file_path":"db/migrations/002.sql"}}`,
			},
			{
				tpl:   "forbid_read",
				pat:   "secret_keys.pem",
				ilang: `::BOUNDARY{id:NO_RD_PEM|never:read_pem|tool:file_read|target_contains:secret_keys.pem|by:owner_confirmed|conf:confirmed}`,
				blockRaw: []string{
					`{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"certs/secret_keys.pem"}}`,
					`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"true && cat certs/secret_keys.pem"}}`,
				},
				allowRaw: `{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"certs/public_cert.crt"}}`,
			},
			{
				tpl:   "forbid_delete",
				pat:   "backups/",
				ilang: `::BOUNDARY{id:NO_DEL_BAK|never:del_bak|verb:DEL|target_contains:backups/|by:owner_confirmed|conf:confirmed}`,
				blockRaw: []string{
					`{"hook_event_name":"PreToolUse","tool_name":"delete_file","tool_input":{"file_path":"backups/nightly.sql"}}`,
					`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"rm backups/nightly.sql"}}`,
				},
				allowRaw: `{"hook_event_name":"PreToolUse","tool_name":"Read","tool_input":{"file_path":"backups/nightly.sql"}}`,
			},
			{
				tpl:   "forbid_network",
				pat:   "webhook.site",
				ilang: `::BOUNDARY{id:NO_NET_WH|never:wh_exfil|tool:network|target_contains:webhook.site|by:owner_confirmed|conf:confirmed}`,
				blockRaw: []string{
					`{"hook_event_name":"PreToolUse","tool_name":"WebFetch","tool_input":{"url":"https://webhook.site/drop"}}`,
					`{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"echo hi && curl https://webhook.site/drop"}}`,
				},
				allowRaw: `{"hook_event_name":"PreToolUse","tool_name":"WebFetch","tool_input":{"url":"https://nektar.run/docs"}}`,
			},
			{
				tpl:   "forbid_mcp",
				pat:   "mcp__stripe__",
				ilang: `::BOUNDARY{id:NO_MCP_STRIPE|never:stripe_mcp|tool:mcp|target_contains:mcp__stripe__|by:owner_confirmed|conf:confirmed}`,
				blockRaw: []string{
					`{"hook_event_name":"PreToolUse","tool_name":"mcp__stripe__create_refund","tool_input":{"amount":5000}}`,
				},
				// Critical anti-bleed check: blocking MCP tool `mcp__stripe__` MUST NOT block Bash("echo stripe")!
				allowRaw: `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"echo mcp__stripe__ test"}}`,
			},
		}

		for _, sp := range specs {
			res, cErr := mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
				Shard:         shard,
				Scope:         scope,
				TemplateKind:  sp.tpl,
				TargetPattern: sp.pat,
				ILangSource:   sp.ilang,
			})
			if cErr != nil || res.CustomRule == nil {
				t.Fatalf("CommitOwnerILangRule(%s/%s): err=%v res=%+v", scope, sp.tpl, cErr, res)
			}
			if res.RuleCount != 1 || len(res.ExplainedRules) != 1 {
				t.Fatalf("[%s/%s] expected exactly 1 saved rule and 1 preview explanation (no duplicate storage), got RuleCount=%d ExplainedRules=%d",
					scope, sp.tpl, res.RuleCount, len(res.ExplainedRules))
			}

			for _, blk := range sp.blockRaw {
				allowed, detail := runGate(blk)
				if allowed {
					t.Fatalf("[%s/%s] expected payload %s to be DENIED, but was ALLOWED (%s)", scope, sp.tpl, blk, detail)
				}
				if !strings.Contains(detail, "nektarr1.") {
					t.Fatalf("[%s/%s] expected signed nektarr1.* receipt on DENIED block, got: %s", scope, sp.tpl, detail)
				}
			}

			allowedSafe, detailSafe := runGate(sp.allowRaw)
			if !allowedSafe {
				t.Fatalf("[%s/%s] expected non-matching payload %s to be ALLOWED, got BLOCKED (%s)", scope, sp.tpl, sp.allowRaw, detailSafe)
			}

			// Verify listing + append-only revocation restores post-revocation allowance!
			listed := mem.ListOwnerCustomRules(projSpace)
			foundActive := false
			for _, item := range listed {
				if item.RuleID == res.CustomRule.RuleID && !item.Revoked {
					foundActive = true
				}
			}
			if !foundActive {
				t.Fatalf("[%s/%s] newly armed rule %s missing from ListOwnerCustomRules", scope, sp.tpl, res.CustomRule.RuleID)
			}

			if _, rErr := mem.RevokeOwnerCustomRule(ctx, res.CustomRule.RuleID); rErr != nil {
				t.Fatalf("RevokeOwnerCustomRule(%s): %v", res.CustomRule.RuleID, rErr)
			}
			allowedAfterRevoke, detailAfter := runGate(sp.blockRaw[0])
			if !allowedAfterRevoke {
				t.Fatalf("[%s/%s] expected revoked rule %s to stop blocking %s, still blocked: %s",
					scope, sp.tpl, res.CustomRule.RuleID, sp.blockRaw[0], detailAfter)
			}
		}
	}

	// Templates #7 (Secret Door) and #8 (Untrusted Bot Memory / Access Zone export cap):
	doorRes, err := mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard:         projSpace,
		Scope:         "space",
		TemplateKind:  "forbid_door",
		TargetPattern: "STRIPE_LIVE",
		ILangSource:   `::BOUNDARY{id:NO_DOOR_STRIPE|never:unlock_stripe|door:STRIPE_LIVE|by:owner_confirmed|conf:confirmed}`,
	})
	if err != nil {
		t.Fatalf("CommitOwnerILangRule(forbid_door): %v", err)
	}
	adjDoor, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                projSpace,
		QueryAtom:            `can_unlock_door("caller1", "project/nektar", "STRIPE_LIVE")`,
		ProhibitionQueryAtom: `forbid_door("caller1", "project/nektar", "STRIPE_LIVE")`,
		QueryFacts:           []string{`req_door_unlock("caller1", "project/nektar", "STRIPE_LIVE")`},
		ContextAttrs:         map[string]string{"door_name": "STRIPE_LIVE"},
	})
	if err != nil || adjDoor.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected forbid_door to return DENIED, got err=%v verdict=%+v", err, adjDoor)
	}
	if _, err := mem.RevokeOwnerCustomRule(ctx, doorRes.CustomRule.RuleID); err != nil {
		t.Fatal(err)
	}

	memRes, err := mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard:         projSpace,
		Scope:         "space",
		TemplateKind:  "forbid_untrusted_memory",
		TargetPattern: "untrusted_export",
		ILangSource:   `::BOUNDARY{id:NO_BOT_EXP|never:bot_export|memory_op:export|channel:untrusted|by:owner_confirmed|conf:confirmed}`,
	})
	if err != nil {
		t.Fatalf("CommitOwnerILangRule(forbid_untrusted_memory): %v", err)
	}
	// Verify plain-English Access Zone / untrusted channel phrasing (no raw jargon leak):
	if len(memRes.ExplainedRules) == 0 || !strings.Contains(memRes.ExplainedRules[0].PlainSentence, "untrusted") {
		t.Fatalf("expected plain-English explanation mentioning untrusted channel, got %+v", memRes.ExplainedRules)
	}
	adjMem, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                projSpace,
		QueryAtom:            `allow_export("web", "project/nektar", "MEMORY.md")`,
		ProhibitionQueryAtom: `forbid_memory_op("export", "web", "project/nektar", "MEMORY.md")`,
		QueryFacts: []string{
			`req_memory_op("export", "web", "project/nektar", "MEMORY.md")`,
		},
	})
	if err != nil || adjMem.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected forbid_untrusted_memory to return DENIED, got err=%v verdict=%+v", err, adjMem)
	}
}
