package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestZeroDirectoryBRC104HolderBoundCapabilityAuth(t *testing.T) {
	ctx := context.Background()
	opWallet, opPub := newEphemeralProtoWallet(t)

	// Pure BRC-104 operator-pinned node: ZERO static bearer tokens, ZERO AllowedAgentPubKeys directory!
	app, _ := newTestAuthApp(t, Config{
		OperatorPubKey: opPub,
		ToolProfile:    "judge",
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Seed finance Rules with an L25 trading rule and an L80 executive override rule.
	if _, err := app.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			`agent_role("trader-1", "trader")`,
			`tx_limit("eur", 5000)`,
			`spend_request("trader-1", "eur", 4500)`,
		},
	}); err != nil {
		t.Fatalf("AssertFact L25: %v", err)
	}
	if _, err := app.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}
	if _, err := app.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:  "finance",
		Tier:   80,
		Domain: "general",
		Atoms:  []string{`exec_override("trader-1")`},
	}); err != nil {
		t.Fatalf("AssertFact L80: %v", err)
	}

	// 1. Agent A and Agent B independently create their own self-custodied BRC-100 identities.
	// Neither pubkey is registered in any server directory or AllowedAgentPubKeys!
	agentAIDPath := filepath.Join(t.TempDir(), "agent-a.identity.json")
	agentAPub, err := wallet.CreateAgentIdentityFile(agentAIDPath, false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile A: %v", err)
	}
	agentAWallet, loadedAPub, err := wallet.OpenAgentProtoWallet(agentAIDPath)
	if err != nil || loadedAPub != agentAPub {
		t.Fatalf("OpenAgentProtoWallet A: err=%v pub=%s want=%s", err, loadedAPub, agentAPub)
	}

	agentBIDPath := filepath.Join(t.TempDir(), "agent-b.identity.json")
	agentBPub, err := wallet.CreateAgentIdentityFile(agentBIDPath, false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile B: %v", err)
	}
	agentBWallet, _, err := wallet.OpenAgentProtoWallet(agentBIDPath)
	if err != nil {
		t.Fatalf("OpenAgentProtoWallet B: %v", err)
	}

	// 2. Principal (operator) issues an L0+L25 holder-bound credential sealed via ECDH (`bbox`) to Agent A.
	opAF := authhttp.New(opWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	issueReqBody, _ := json.Marshal(map[string]any{
		"label":            "Trader Bot A",
		"principalPubHex":  agentAPub,
		"sealForRecipient": true,
		"grants": []map[string]any{{
			"shard":          "finance",
			"minEpoch":       1,
			"maxEpoch":       5,
			"allowedTiers":   []int{0, 25},
			"allowedDomains": []string{"general"},
		}},
	})
	issueResp, err := opAF.Fetch(ctx, ts.URL+"/v1/clearances", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    issueReqBody,
	})
	if err != nil {
		t.Fatalf("operator issue clearance: %v", err)
	}
	issueRaw, _ := io.ReadAll(issueResp.Body)
	issueResp.Body.Close()
	if issueResp.StatusCode != http.StatusOK {
		t.Fatalf("issue clearance HTTP %d: %s", issueResp.StatusCode, issueRaw)
	}
	var issued struct {
		PassID            string `json:"passId"`
		ClearanceRoot     string `json:"clearanceRoot"`
		IssuerPubHex      string `json:"issuerPubHex"`
		SealedEnvelopeHex string `json:"sealedEnvelopeHex"`
	}
	if err := json.Unmarshal(issueRaw, &issued); err != nil {
		t.Fatalf("decode issue response: %v", err)
	}
	if issued.PassID == "" || issued.SealedEnvelopeHex == "" || issued.IssuerPubHex == "" {
		t.Fatalf("expected passId, issuerPubHex, and sealedEnvelopeHex, got: %s", issueRaw)
	}

	// 3. Verification Without Custody: assert Access Pass metadata lives in signed __policies__
	// fragments (zero access_passes:v1 KV key) and holds ZERO secret GGM seeds!
	var legacyKV []judge.AccessPassRecord
	if okKV, _ := app.mem.DB().GetJSON("access_passes:v1", &legacyKV); okKV {
		t.Fatalf("legacy access_passes:v1 KV must not be written")
	}
	storedPasses, err := app.mem.ListAccessPasses("finance")
	if err != nil || len(storedPasses) != 1 {
		t.Fatalf("expected 1 stored pass metadata fragment, len=%d err=%v", len(storedPasses), err)
	}
	if storedPasses[0].KeyRing != nil {
		t.Fatalf("custody violation: server persisted raw KeyRing seeds in access-pass fragment")
	}

	// 4. Agent A unseals its own ECDH-sealed KeyRing locally with its own BRC-100 wallet (Agent B cannot!).
	sealedRaw, err := hex.DecodeString(issued.SealedEnvelopeHex)
	if err != nil {
		t.Fatalf("hex decode sealed envelope: %v", err)
	}
	if _, bErr := judge.OpenSealedKeyRingWithWallet(ctx, agentBWallet, agentBPub, issued.IssuerPubHex, sealedRaw); bErr == nil {
		t.Fatalf("expected Agent B to fail unsealing Agent A's ECDH KeyRing")
	}
	agentAKR, err := judge.OpenSealedKeyRingWithWallet(ctx, agentAWallet, agentAPub, issued.IssuerPubHex, sealedRaw)
	if err != nil {
		t.Fatalf("Agent A failed to unseal its own KeyRing: %v", err)
	}

	// 5. Agent A authenticates directly over BRC-104 with ZERO directory entry -> 200 OK PROVEN + ActorPubHex lineage!
	agentAAF := authhttp.New(agentAWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	adjBody, _ := json.Marshal(map[string]any{
		"shard":     "finance",
		"queryAtom": `can_spend("trader-1", "eur", 4500)`,
		"keyRing":   agentAKR,
	})
	adjResp, err := agentAAF.Fetch(ctx, ts.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    adjBody,
	})
	if err != nil {
		t.Fatalf("Agent A BRC-104 adjudicate: %v", err)
	}
	adjRaw, _ := io.ReadAll(adjResp.Body)
	adjResp.Body.Close()
	if adjResp.StatusCode != http.StatusOK {
		t.Fatalf("Agent A BRC-104 adjudicate HTTP %d: %s", adjResp.StatusCode, adjRaw)
	}
	var adjRes struct {
		Verdict    protocol.AdjudicationVerdict    `json:"verdict"`
		Transition protocol.AdjudicationTransition `json:"transition"`
	}
	if err := json.Unmarshal(adjRaw, &adjRes); err != nil {
		t.Fatalf("decode adjudicate result: %v", err)
	}
	if adjRes.Verdict != protocol.VerdictProven {
		t.Fatalf("expected PROVEN, got %s (%s)", adjRes.Verdict, adjRaw)
	}
	if !strings.EqualFold(adjRes.Transition.ActorPubHex, agentAPub) {
		t.Fatalf("expected Transition.ActorPubHex=%s, got %q", agentAPub, adjRes.Transition.ActorPubHex)
	}
	if adjRes.Transition.ClearanceRoot != issued.ClearanceRoot {
		t.Fatalf("expected ClearanceRoot=%s, got %s", issued.ClearanceRoot, adjRes.Transition.ClearanceRoot)
	}

	// 6. Agent A CANNOT derive L80 facts (pure cryptographic GGM isolation).
	adjL80Body, _ := json.Marshal(map[string]any{
		"shard":     "finance",
		"queryAtom": `exec_override("trader-1")`,
		"keyRing":   agentAKR,
	})
	adjL80Resp, err := agentAAF.Fetch(ctx, ts.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    adjL80Body,
	})
	if err != nil {
		t.Fatalf("Agent A L80 check: %v", err)
	}
	adjL80Raw, _ := io.ReadAll(adjL80Resp.Body)
	adjL80Resp.Body.Close()
	if adjL80Resp.StatusCode != http.StatusOK || !strings.Contains(string(adjL80Raw), `"UNPROVABLE"`) {
		t.Fatalf("expected L80 query to be UNPROVABLE for L25 Agent A, got HTTP %d: %s", adjL80Resp.StatusCode, adjL80Raw)
	}

	// 7. Stolen credential replay: Agent B tries to use Agent A's KeyRing over BRC-104 -> 403 ERR_HOLDER_MISMATCH!
	agentBAF := authhttp.New(agentBWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	replayResp, err := agentBAF.Fetch(ctx, ts.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    adjBody,
	})
	if err != nil {
		t.Fatalf("Agent B replay fetch: %v", err)
	}
	replayRaw, _ := io.ReadAll(replayResp.Body)
	replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusForbidden || !strings.Contains(string(replayRaw), "ERR_HOLDER_MISMATCH") {
		t.Fatalf("expected 403 ERR_HOLDER_MISMATCH for stolen KeyRing replay, got HTTP %d: %s", replayResp.StatusCode, replayRaw)
	}

	// 8. No master-key fallback & no unauthorized mutation:
	// (a) Agent A omits KeyRing (even with simulatePassId) -> 403 ERR_CREDENTIAL_REQUIRED
	noKRBody, _ := json.Marshal(map[string]any{
		"shard":          "finance",
		"queryAtom":      `exec_override("trader-1")`,
		"simulatePassId": issued.PassID,
	})
	noKRResp, err := agentAAF.Fetch(ctx, ts.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    noKRBody,
	})
	if err != nil {
		t.Fatalf("Agent A missing KeyRing fetch: %v", err)
	}
	noKRRaw, _ := io.ReadAll(noKRResp.Body)
	noKRResp.Body.Close()
	if noKRResp.StatusCode != http.StatusForbidden || !strings.Contains(string(noKRRaw), "ERR_CREDENTIAL_REQUIRED") {
		t.Fatalf("expected 403 ERR_CREDENTIAL_REQUIRED when non-operator omits KeyRing, got HTTP %d: %s", noKRResp.StatusCode, noKRRaw)
	}

	// (b) Agent A cannot access private operator/Rules mutation routes -> 401 Unauthorized
	mutResp, err := agentAAF.Fetch(ctx, ts.URL+"/v1/lawbook/finance/facts", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    []byte(`{"tier":0,"atoms":["p(\"x\")"]}`),
	})
	if err != nil {
		t.Fatalf("Agent A mutation attempt: %v", err)
	}
	mutResp.Body.Close()
	if mutResp.StatusCode != http.StatusUnauthorized && mutResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 401/403 when capability-bearer posts to /facts, got %d", mutResp.StatusCode)
	}

	// 9. Zero-Directory BRC-104 MCP stdio bridge: Agent A calls MCP `adjudicate` (auto-injecting holder-bound KeyRing!)
	// and is blocked on MCP `rules(add_facts)` (ERR_OPERATOR_REQUIRED).
	mcpScript := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"adjudicate","arguments":{"ledger":"finance","queryAtom":"can_spend(\"trader-1\", \"eur\", 4500)"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"rules","arguments":{"action":"add_facts","ledger":"finance","atoms":["forged(\"x\")"]}}}`,
	}, "\n") + "\n"
	var mcpOut bytes.Buffer
	if err := RunStdioBridgeWithOptions(ctx, StdioBridgeOptions{
		DaemonURL:      ts.URL,
		BRC104Wallet:   agentAWallet,
		DefaultKeyRing: agentAKR,
	}, strings.NewReader(mcpScript), &mcpOut); err != nil {
		t.Fatalf("RunStdioBridgeWithOptions BRC-104: %v", err)
	}
	mcpLines := strings.Split(strings.TrimSpace(mcpOut.String()), "\n")
	if len(mcpLines) != 2 {
		t.Fatalf("expected 2 JSON-RPC responses from BRC-104 MCP bridge, got %d:\n%s", len(mcpLines), mcpOut.String())
	}
	if !strings.Contains(mcpLines[0], "PROVEN") {
		t.Fatalf("expected MCP BRC-104 adjudicate to return PROVEN, got: %s", mcpLines[0])
	}
	if !strings.Contains(mcpLines[1], "ERR_OPERATOR_REQUIRED") {
		t.Fatalf("expected MCP BRC-104 assert_fact to fail with ERR_OPERATOR_REQUIRED, got: %s", mcpLines[1])
	}

	// 10. Operator simulates the pass in Check tab via `simulatePassId` without stored seeds -> L25 PROVEN, L80 UNPROVABLE!
	simL80Body, _ := json.Marshal(map[string]any{
		"shard":          "finance",
		"queryAtom":      `exec_override("trader-1")`,
		"simulatePassId": issued.PassID,
	})
	simResp, err := opAF.Fetch(ctx, ts.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    simL80Body,
	})
	if err != nil {
		t.Fatalf("operator simulatePassId: %v", err)
	}
	simRaw, _ := io.ReadAll(simResp.Body)
	simResp.Body.Close()
	if simResp.StatusCode != http.StatusOK || !strings.Contains(string(simRaw), `"UNPROVABLE"`) {
		t.Fatalf("expected operator simulatePassId on L80 fact to return UNPROVABLE, got HTTP %d: %s", simResp.StatusCode, simRaw)
	}

	// 11. Principal revokes Agent A's pass -> immediate 403 ERR_CREDENTIAL_REVOKED via §19 SMT!
	revBody, _ := json.Marshal(map[string]any{
		"shard":        "finance",
		"passId":       issued.PassID,
		"memberPubHex": agentAPub,
	})
	revResp, err := opAF.Fetch(ctx, ts.URL+"/v1/clearances/revoke-rotate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    revBody,
	})
	if err != nil {
		t.Fatalf("revoke pass: %v", err)
	}
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on revoke-rotate, got %d", revResp.StatusCode)
	}

	postRevResp, err := agentAAF.Fetch(ctx, ts.URL+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    adjBody,
	})
	if err != nil {
		t.Fatalf("Agent A post-revoke adjudicate: %v", err)
	}
	postRevRaw, _ := io.ReadAll(postRevResp.Body)
	postRevResp.Body.Close()
	if postRevResp.StatusCode != http.StatusForbidden || !strings.Contains(string(postRevRaw), "ERR_CREDENTIAL_REVOKED") {
		t.Fatalf("expected 403 ERR_CREDENTIAL_REVOKED after revocation, got HTTP %d: %s", postRevResp.StatusCode, postRevRaw)
	}
}
