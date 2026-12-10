package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/nli"
)

func TestPlaygroundRelevanceGatingRejectsUnrelatedShortQuery(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	t.Setenv("NEKTAR_LLM_URL", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")

	tb := newMECETestToolbox(t, "memory")
	svc := tb.mem
	ctx := context.Background()
	for _, txt := range []string{
		"messi is the best soccer worldwide",
		"Devin docked Nektar v0.1 on this Windows machine and verified the first Memory Receipt for user nedzo on 2026-12-07.",
		"Nektar onboarding check on 2026-12-08: nektar v0.1.0 is up on mainnet profile at http://127.0.0.1:18420.",
	} {
		if _, err := svc.Remember(ctx, memory.RememberInput{Shard: "market-ops", Text: txt}); err != nil {
			t.Fatalf("Remember: %v", err)
		}
	}

	// 1. Short/unrelated query ("who is the g?") MUST NOT dump the 3 most recent unrelated notes!
	res, err := tb.RunPlaygroundLocal(ctx, "who is the g?", "all", "")
	if err != nil {
		t.Fatalf("RunPlaygroundLocal: %v", err)
	}
	if res.Grounded {
		t.Fatalf("expected honest ungrounded refusal for 'who is the g?', got grounded answer: %q", res.Answer)
	}
	if res.ReceiptToken != "" {
		t.Fatalf("expected no receipt token for ungrounded query, got %q", res.ReceiptToken)
	}

	// 2. Relevant query without LLM must return ONLY the matching note (never unrelated onboarding notes!).
	hitRes, err := tb.RunPlaygroundLocal(ctx, "Who is the best soccer player?", "all", "")
	if err != nil {
		t.Fatalf("RunPlaygroundLocal soccer: %v", err)
	}
	if !hitRes.Grounded {
		t.Fatalf("expected grounded answer for soccer query, got: %+v", hitRes)
	}
	if !strings.Contains(strings.ToLower(hitRes.Answer), "messi") {
		t.Fatalf("expected Messi fact in answer, got: %q", hitRes.Answer)
	}
	if strings.Contains(strings.ToLower(hitRes.Answer), "onboarding") || strings.Contains(strings.ToLower(hitRes.Answer), "windows") {
		t.Fatalf("unrelated onboarding notes leaked into focused answer: %q", hitRes.Answer)
	}
}

func TestPlaygroundParaphraseSynthesisWithMockOllamaStripsHallucinationAndVerifiesOffline(t *testing.T) {
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/chat") {
			http.NotFound(w, r)
			return
		}
		var reqBody struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		userMsg := ""
		for _, m := range reqBody.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		var reply string
		if strings.Contains(strings.ToLower(userMsg), "mars") {
			reply = `{"grounded":false,"claims":[]}`
		} else {
			// Return one faithful paraphrase AND one hallucinated sentence to verify hallucination stripping!
			reply = `{"grounded":true,"claims":[` +
				`{"text":"According to your notes, Messi is widely regarded as the best soccer player worldwide.","sourceIndex":1,"quote":"messi is the best soccer worldwide"},` +
				`{"text":"Ronaldo won 99 Mars championships in 2099.","sourceIndex":1,"quote":"messi is the best soccer worldwide"}` +
				`]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": reply},
		})
	}))
	defer ollamaSrv.Close()

	t.Setenv("NEKTAR_LLM_URL", ollamaSrv.URL+"/api/chat")
	t.Setenv("NEKTAR_LLM_MODEL", "qwen2.5:7b")

	tb := newMECETestToolbox(t, "memory")
	svc := tb.mem
	ctx := context.Background()
	if _, err := svc.Remember(ctx, memory.RememberInput{Shard: "sports", Text: "messi is the best soccer worldwide"}); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if _, err := svc.AnchorShard(ctx, "sports"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}

	// 1. Natural Two-Layer mode signs exact proven claim in Layer 1 (GREEN verdict!) while
	// presenting the drift-checked AI paraphrase in Layer 2.
	res, err := tb.RunPlaygroundLocalWithGates(ctx, "Who is the best soccer player?", "all", "", playgroundGateOpts{
		style: "natural",
	})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates natural: %v", err)
	}
	if !res.Grounded || res.ReceiptToken == "" {
		t.Fatalf("expected grounded paraphrased answer with receipt, got %+v", res)
	}
	if res.Verdict != "green" {
		t.Fatalf("expected Two-Layer GREEN verdict over exact proven core, got %q", res.Verdict)
	}
	if res.ProvenAnswer != "messi is the best soccer worldwide" {
		t.Fatalf("expected Layer 1 ProvenAnswer to equal exact signed text, got %q", res.ProvenAnswer)
	}
	if res.Presentation == nil || res.Presentation.Kind != "constrained_paraphrase" {
		t.Fatalf("expected constrained_paraphrase Presentation, got %+v", res.Presentation)
	}
	if res.Presentation.HonestyNote != HonestyNoteParaphrase {
		t.Fatalf("expected honesty note %q, got %q", HonestyNoteParaphrase, res.Presentation.HonestyNote)
	}
	if strings.Contains(strings.ToLower(res.Presentation.HonestyNote), "zero drift") ||
		strings.Contains(strings.ToLower(res.Presentation.HonestyNote), "zero-drift") {
		t.Fatalf("honesty-rule violation: AI rephrasing must never claim zero drift: %q", res.Presentation.HonestyNote)
	}
	if !strings.Contains(res.Answer, "According to your notes, Messi is widely regarded as the best soccer player worldwide.") {
		t.Fatalf("expected natural paraphrase in answer, got %q", res.Answer)
	}
	if strings.Contains(res.Answer, "Ronaldo") || strings.Contains(res.Answer, "2099") {
		t.Fatalf("expected hallucinated claim to be stripped, got %q", res.Answer)
	}
	if len(res.VerifiedSpans) == 0 {
		t.Fatalf("expected verified spans on paraphrased answer")
	}

	// Offline zero-SQLite AuditBundle verification must pass with GREEN verdict AND StrictFormalGrounding!
	bundle, err := svc.ExportAuditBundle(ctx, res.ReceiptToken, "", true)
	if err != nil {
		t.Fatalf("ExportAuditBundle: %v", err)
	}
	auditVer, err := memory.VerifyAuditBundle(ctx, bundle, memory.AuditVerifyOptions{
		Tracker:      svc.Chain().Tracker(),
		RequireMined: true,
	})
	if err != nil || !auditVer.OK || auditVer.Verdict != "green" {
		t.Fatalf("expected offline VerifyAuditBundle(RequireMined) to pass GREEN, got: %+v err=%v", auditVer, err)
	}

	// 2. Explicit style="exact" bypasses LLM and returns deterministic zero-drift verbatim note text.
	exactRes, err := tb.RunPlaygroundLocalWithGates(ctx, "Who is the best soccer player?", "all", "", playgroundGateOpts{
		style: "exact",
	})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates exact: %v", err)
	}
	if !exactRes.Grounded || exactRes.Answer != "messi is the best soccer worldwide" {
		t.Fatalf("expected exact verbatim note in exact style, got %q", exactRes.Answer)
	}
	if exactRes.Presentation == nil || exactRes.Presentation.Kind != "deterministic" || exactRes.Presentation.HonestyNote != HonestyNoteDeterministic {
		t.Fatalf("expected deterministic presentation on exact mode, got %+v", exactRes.Presentation)
	}
}

func TestTwoLayerKeyedPartialFallbackNoDuplicates(t *testing.T) {
	// 3 failover runbook notes; mock LLM faithfully paraphrases #1 and #3, but introduces
	// deontic + numeric-hedging drift on #2 ("must drain for 15s" -> "should drain for about 15s").
	// Keyed fallback must replace ONLY #2 in-place with its exact proven claim and duplicate nothing.
	note1 := "Failover runbook caps automated failover retries at 3 attempts."
	note2 := "Failover runbook requires primary node must drain connections for 15s."
	note3 := "Failover runbook escalates unresolved failover alerts to pagerduty-tier2."

	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reply := `{"grounded":true,"claims":[` +
			`{"text":"Automated failover retries are capped at 3 attempts under the failover runbook.","sourceIndex":1,"quote":"` + note1 + `"},` +
			`{"text":"Under the failover runbook, the primary node should drain connections for about 15s.","sourceIndex":2,"quote":"` + note2 + `"},` +
			`{"text":"Unresolved failover alerts escalate directly to pagerduty-tier2 per the failover runbook.","sourceIndex":3,"quote":"` + note3 + `"}` +
			`]}`
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": reply},
		})
	}))
	defer ollamaSrv.Close()

	t.Setenv("NEKTAR_LLM_URL", ollamaSrv.URL+"/api/chat")
	t.Setenv("NEKTAR_LLM_MODEL", "gemma3:1b")

	tb := newMECETestToolbox(t, "memory")
	svc := tb.mem
	ctx := context.Background()
	for _, n := range []string{note1, note2, note3} {
		if _, err := svc.Remember(ctx, memory.RememberInput{Shard: "runbook", Text: n}); err != nil {
			t.Fatalf("Remember: %v", err)
		}
	}
	if _, err := svc.AnchorShard(ctx, "runbook"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}

	res, err := tb.RunPlaygroundLocalWithGates(ctx, "What does the failover runbook require?", "all", "", playgroundGateOpts{
		style: "natural",
	})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates: %v", err)
	}
	if !res.Grounded || res.Verdict != "green" {
		t.Fatalf("expected grounded GREEN Two-Layer result, got grounded=%v verdict=%q", res.Grounded, res.Verdict)
	}
	// Drifted sentence #2 ("should drain ... about 15s") MUST NOT appear; exact note2 MUST appear once.
	if strings.Contains(strings.ToLower(res.Answer), "should drain") || strings.Contains(strings.ToLower(res.Answer), "about 15s") {
		t.Fatalf("drifted sentence leaked past Epistemic-Drift Gate: %q", res.Answer)
	}
	if strings.Count(res.Answer, note2) != 1 {
		t.Fatalf("expected drifted claim #2 replaced in-place exactly once, got count=%d in %q", strings.Count(res.Answer, note2), res.Answer)
	}
	// Sentences #1 and #3 keep their faithful AI paraphrases without duplicating exact note1 / note3!
	if !strings.Contains(res.Answer, "Automated failover retries are capped at 3 attempts") {
		t.Fatalf("expected claim #1 paraphrase preserved, got %q", res.Answer)
	}
	if !strings.Contains(res.Answer, "Unresolved failover alerts escalate directly to pagerduty-tier2") {
		t.Fatalf("expected claim #3 paraphrase preserved, got %q", res.Answer)
	}
	if strings.Contains(res.Answer, note1) || strings.Contains(res.Answer, note3) {
		t.Fatalf("expected no duplicate exact append for already-paraphrased claims #1/#3, got %q", res.Answer)
	}
}

func TestOutputRulesNegationPrecedenceAndMultiNoteOrder(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	t.Setenv("NEKTAR_LLM_URL", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")

	tb := newMECETestToolbox(t, "memory")
	svc := tb.mem
	ctx := context.Background()

	if _, err := svc.Remember(ctx, memory.RememberInput{
		Shard: "refund-policy",
		Text:  "Customer #4821 approved for $500 refund under policy v2.3.",
	}); err != nil {
		t.Fatalf("Remember fact: %v", err)
	}
	if _, err := svc.AnchorShard(ctx, "refund-policy"); err != nil {
		t.Fatalf("AnchorShard refund-policy: %v", err)
	}

	// 1. Negation-safe parsing: "Never use JSON for summaries; use bullets." must pick bullets, NOT json!
	r1, err := svc.Remember(ctx, memory.RememberInput{
		Shard: "output-rules",
		Text:  "Never use JSON for summaries; use bullets.",
	})
	if err != nil {
		t.Fatalf("Remember output-rules#1: %v", err)
	}
	if _, err := svc.AnchorShard(ctx, "output-rules"); err != nil {
		t.Fatalf("AnchorShard output-rules#1: %v", err)
	}

	res1, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the refund for Customer #4821?", "all", "", playgroundGateOpts{})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates #1: %v", err)
	}
	if !res1.Grounded || res1.Verdict != "green" {
		t.Fatalf("expected grounded GREEN result with output-rules#1, got %+v", res1)
	}
	if res1.Presentation == nil || res1.Presentation.Format != "bullets" || res1.Presentation.Kind != "deterministic" {
		t.Fatalf("expected negated JSON ignored and bullets selected, got %+v", res1.Presentation)
	}
	if !strings.HasPrefix(res1.Answer, "- Customer #4821 approved for $500 refund under policy v2.3.") {
		t.Fatalf("expected bulleted presentation, got %q", res1.Answer)
	}
	// Factual Sources must contain ONLY refund-policy#1 (never counting output-rules#1 as a fact),
	// while AppliedOutputRule and VerifyReceipt carry output-rules#1 with Role="output_rule"!
	if len(res1.Sources) != 1 || res1.Sources[0].Shard != "refund-policy" || res1.CitationsChecked != 1 {
		t.Fatalf("expected 1 factual source (refund-policy), got sources=%+v checked=%d", res1.Sources, res1.CitationsChecked)
	}
	if res1.AppliedOutputRule == nil || res1.AppliedOutputRule.Shard != "output-rules" || res1.AppliedOutputRule.Seq != r1.Seq || res1.AppliedOutputRule.Role != "output_rule" {
		t.Fatalf("expected AppliedOutputRule output-rules#%d with role=output_rule, got %+v", r1.Seq, res1.AppliedOutputRule)
	}
	ver1, err := svc.VerifyReceipt(ctx, res1.ReceiptToken)
	if err != nil || !ver1.OK || ver1.Verdict != "green" {
		t.Fatalf("VerifyReceipt failed: %+v err=%v", ver1, err)
	}
	foundRuleInReceipt := false
	for _, src := range ver1.Sources {
		if src.Shard == "output-rules" && src.Seq == r1.Seq && src.Role == "output_rule" {
			foundRuleInReceipt = true
		}
	}
	if !foundRuleInReceipt {
		t.Fatalf("expected output-rules#%d signed in Receipt.FragmentRefs with role=output_rule, got %+v", r1.Seq, ver1.Sources)
	}

	// 2. Multi-note deterministic order: adding output-rules#2 ("format: table") overrides older seq=1,
	// while explicit manual user choice (format="json") overrides non-mandatory output-rules#2.
	if _, err := svc.Remember(ctx, memory.RememberInput{
		Shard: "output-rules",
		Text:  "format: table",
	}); err != nil {
		t.Fatalf("Remember output-rules#2: %v", err)
	}
	if _, err := svc.AnchorShard(ctx, "output-rules"); err != nil {
		t.Fatalf("AnchorShard output-rules#2: %v", err)
	}

	res2, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the refund for Customer #4821?", "all", "", playgroundGateOpts{})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates #2: %v", err)
	}
	if res2.Presentation == nil || res2.Presentation.Format != "table" || !strings.Contains(res2.Answer, "| Note | Status | Proven Fact |") {
		t.Fatalf("expected newest active output-rules#2 (table) to win over #1, got %+v ans=%q", res2.Presentation, res2.Answer)
	}

	manualJSON, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the refund for Customer #4821?", "all", "", playgroundGateOpts{
		format: "json",
	})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates manual json: %v", err)
	}
	if manualJSON.Presentation == nil || manualJSON.Presentation.Format != "json" {
		t.Fatalf("expected manual format=json to override non-mandatory output-rules#2, got %+v", manualJSON.Presentation)
	}
	var rows []map[string]any
	if uErr := json.Unmarshal([]byte(manualJSON.Answer), &rows); uErr != nil || len(rows) != 1 {
		t.Fatalf("expected valid deterministic JSON array of 1 claim, got err=%v ans=%q", uErr, manualJSON.Answer)
	}

	// 3. Mandatory output-rules#3 beats manual dropdown and sets LockedByRule=true!
	if _, err := svc.Remember(ctx, memory.RememberInput{
		Shard: "output-rules",
		Text:  "format: bullets\nmandatory: true",
	}); err != nil {
		t.Fatalf("Remember output-rules#3: %v", err)
	}
	if _, err := svc.AnchorShard(ctx, "output-rules"); err != nil {
		t.Fatalf("AnchorShard output-rules#3: %v", err)
	}

	res3, err := tb.RunPlaygroundLocalWithGates(ctx, "What is the refund for Customer #4821?", "all", "", playgroundGateOpts{
		format: "table",
	})
	if err != nil {
		t.Fatalf("RunPlaygroundLocalWithGates #3 mandatory: %v", err)
	}
	if res3.Presentation == nil || res3.Presentation.Format != "bullets" || !res3.Presentation.LockedByRule {
		t.Fatalf("expected mandatory output-rules#3 to lock format=bullets over manual table, got %+v", res3.Presentation)
	}
}

type mockNLIVerifier struct {
	fn func(premise, hypothesis string) nli.Verdict
}

func (m *mockNLIVerifier) VerifyEntailment(_ context.Context, premise, hypothesis string) (nli.Verdict, error) {
	return m.fn(premise, hypothesis), nil
}
func (m *mockNLIVerifier) ModelID() string  { return "mock-nli-deberta" }
func (m *mockNLIVerifier) Provider() string { return "mock" }
func (m *mockNLIVerifier) Close() error     { return nil }

func TestPlaygroundRejectsCategorySubstitutionPhoneVsCar(t *testing.T) {
	// Mock an adversarial LLM that hallucinates "Your favorite car is Samsung." even when
	// the only note is "samsung is my favorite phone".
	advLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/api/chat") {
			http.NotFound(w, r)
			return
		}
		var reqBody struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		userMsg := ""
		for _, m := range reqBody.Messages {
			if m.Role == "user" {
				userMsg = strings.ToLower(m.Content)
			}
		}
		reply := `{"grounded":true,"claims":[{"text":"Your favorite phone is Samsung.","sourceIndex":1,"quote":"samsung is my favorite phone"}]}`
		if strings.Contains(userMsg, "car") {
			reply = `{"grounded":true,"claims":[{"text":"Your favorite car is Samsung.","sourceIndex":1,"quote":"samsung is my favorite phone"}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": reply},
		})
	}))
	defer advLLM.Close()

	tb := newMECETestToolbox(t, "memory")
	ctx := context.Background()
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "default", Text: "samsung is my favorite phone"}); err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if _, err := tb.mem.AnchorShard(ctx, "default"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}

	// 1. Exact mode (no LLM): "what is my favorite car?" MUST refuse honestly (prose/v3 rejects JJ-only match on "favorite").
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	t.Setenv("NEKTAR_LLM_URL", "")
	exactCar, err := tb.RunPlaygroundLocalWithGates(ctx, "what is my favorite car?", "all", "", playgroundGateOpts{style: "exact"})
	if err != nil {
		t.Fatalf("exact car: %v", err)
	}
	if exactCar.Grounded || exactCar.ReceiptToken != "" {
		t.Fatalf("expected honest refusal in exact mode for car question, got grounded=%v ans=%q", exactCar.Grounded, exactCar.Answer)
	}

	// 2. Natural mode with adversarial LLM: MUST still refuse honestly with zero receipt (Tier 1 prose/v3 + no off-topic fallback).
	t.Setenv("NEKTAR_NO_AUTO_LLM", "")
	t.Setenv("NEKTAR_LLM_URL", advLLM.URL+"/api/chat")
	t.Setenv("NEKTAR_LLM_MODEL", "adv-mock")
	natCar, err := tb.RunPlaygroundLocalWithGates(ctx, "what is my favorite car?", "all", "", playgroundGateOpts{style: "natural"})
	if err != nil {
		t.Fatalf("natural car: %v", err)
	}
	if natCar.Grounded || natCar.ReceiptToken != "" {
		t.Fatalf("expected honest refusal for adversarial car hallucination, got grounded=%v ans=%q", natCar.Grounded, natCar.Answer)
	}

	// 3. Legitimate phone queries (including typo "afvorite") MUST succeed and cite the phone note.
	for _, q := range []string{"what is my favorite phone?", "what is my afvorite phone?"} {
		phoneRes, err := tb.RunPlaygroundLocalWithGates(ctx, q, "all", "", playgroundGateOpts{style: "natural"})
		if err != nil {
			t.Fatalf("phone query %q: %v", q, err)
		}
		if !phoneRes.Grounded || phoneRes.ReceiptToken == "" || !strings.Contains(strings.ToLower(phoneRes.Answer), "samsung") {
			t.Fatalf("expected grounded Samsung answer for %q, got grounded=%v ans=%q", q, phoneRes.Grounded, phoneRes.Answer)
		}
	}

	// 4. Tier 2 NLI verifier attached: catches subtle semantic contradiction even if Tier 1 lexical/POS passes.
	nliMgr := nli.NewManager(nli.Config{Provider: "off"})
	nliMgr.AttachBackend(&mockNLIVerifier{
		fn: func(premise, hypothesis string) nli.Verdict {
			if strings.Contains(strings.ToLower(hypothesis), "car") {
				return nli.Verdict{Entailment: 0.004, Neutral: 0.174, Contradiction: 0.822, Label: "contradiction", Model: "mock-nli-deberta", Provider: "mock"}
			}
			return nli.Verdict{Entailment: 0.995, Neutral: 0.005, Contradiction: 0.000, Label: "entailment", Model: "mock-nli-deberta", Provider: "mock"}
		},
	})
	tb.SetNLIManager(nliMgr)
	phoneNLI, err := tb.RunPlaygroundLocalWithGates(ctx, "what is my favorite phone?", "all", "", playgroundGateOpts{style: "natural"})
	if err != nil || !phoneNLI.Grounded {
		t.Fatalf("expected Tier 2 NLI to accept faithful phone answer, got err=%v res=%+v", err, phoneNLI)
	}
	foundNLITrace := false
	for _, tr := range phoneNLI.ToolTrace {
		if strings.Contains(tr.Detail, "mock-nli-deberta") {
			foundNLITrace = true
		}
	}
	if !foundNLITrace {
		t.Fatalf("expected NLI model name in ToolTrace, got %+v", phoneNLI.ToolTrace)
	}

	// 5. When the note genuinely matches the question ("phone") and Tier 2 NLI rejects a bad LLM
	// paraphrase, Playground MUST fall back in-place to the exact verified note quote (never refuse!).
	nliReject := nli.NewManager(nli.Config{Provider: "off"})
	nliReject.AttachBackend(&mockNLIVerifier{
		fn: func(_, _ string) nli.Verdict {
			return nli.Verdict{Entailment: 0.05, Neutral: 0.15, Contradiction: 0.80, Label: "contradiction", Model: "mock-nli-strict", Provider: "mock"}
		},
	})
	tb.SetNLIManager(nliReject)
	fallbackRes, err := tb.RunPlaygroundLocalWithGates(ctx, "what is my favorite phone?", "all", "", playgroundGateOpts{style: "natural"})
	if err != nil {
		t.Fatalf("NLI fallback query: %v", err)
	}
	if !fallbackRes.Grounded || fallbackRes.ReceiptToken == "" || !strings.Contains(strings.ToLower(fallbackRes.Answer), "samsung is my favorite phone") {
		t.Fatalf("expected exact-quote fallback when NLI rejects paraphrase of matching note, got grounded=%v ans=%q", fallbackRes.Grounded, fallbackRes.Answer)
	}
}

func TestPlaygroundMultiTurnWhoElseFollowUp(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	t.Setenv("NEKTAR_LLM_URL", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")

	tb := newMECETestToolbox(t, "memory")
	ctx := context.Background()
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "crypto", Text: "craig lives in thailand"}); err != nil {
		t.Fatalf("Remember craig: %v", err)
	}
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "default", Text: "iniesta lives in japan"}); err != nil {
		t.Fatalf("Remember iniesta: %v", err)
	}
	if _, err := tb.mem.AnchorShard(ctx, "crypto"); err != nil {
		t.Fatalf("Anchor crypto: %v", err)
	}
	if _, err := tb.mem.AnchorShard(ctx, "default"); err != nil {
		t.Fatalf("Anchor default: %v", err)
	}

	// Turn 1: "who lives in thailand?" -> Craig only (NOT Iniesta!).
	turn1, err := tb.RunPlaygroundLocalWithGates(ctx, "who lives in thailand?", "all", "", playgroundGateOpts{style: "natural"})
	if err != nil {
		t.Fatalf("turn1: %v", err)
	}
	if !turn1.Grounded || !strings.Contains(strings.ToLower(turn1.Answer), "craig") || strings.Contains(strings.ToLower(turn1.Answer), "iniesta") {
		t.Fatalf("expected Turn 1 to answer Craig only, got grounded=%v ans=%q", turn1.Grounded, turn1.Answer)
	}

	// Turn 2: "who else lives in thailand?" with Turn 1 history -> MUST refuse honestly (no Craig repeat, no Iniesta leak!).
	hist := []PlaygroundHistoryTurn{{
		Question:  "who lives in thailand?",
		Answer:    turn1.Answer,
		CitedRefs: []string{"crypto#1"},
	}}
	turn2, err := tb.RunPlaygroundLocalWithGates(ctx, "who else lives in thailand?", "all", "", playgroundGateOpts{
		style:   "natural",
		history: hist,
	})
	if err != nil {
		t.Fatalf("turn2: %v", err)
	}
	if turn2.Grounded || turn2.ReceiptToken != "" {
		t.Fatalf("expected honest ungrounded refusal when no one else lives in Thailand, got grounded=%v ans=%q", turn2.Grounded, turn2.Answer)
	}

	// Turn 3: After saving another Thailand resident ("alice lives in thailand"), "who else lives in thailand?" MUST return ONLY Alice!
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "crypto", Text: "alice lives in thailand"}); err != nil {
		t.Fatalf("Remember alice: %v", err)
	}
	if _, err := tb.mem.AnchorShard(ctx, "crypto"); err != nil {
		t.Fatalf("Anchor crypto#2: %v", err)
	}
	turn3, err := tb.RunPlaygroundLocalWithGates(ctx, "who else lives in thailand?", "all", "", playgroundGateOpts{
		style:   "natural",
		history: hist,
	})
	if err != nil {
		t.Fatalf("turn3: %v", err)
	}
	if !turn3.Grounded || !strings.Contains(strings.ToLower(turn3.Answer), "alice") || strings.Contains(strings.ToLower(turn3.Answer), "craig") || strings.Contains(strings.ToLower(turn3.Answer), "iniesta") {
		t.Fatalf("expected Turn 3 to answer ONLY Alice (excluding prior Craig and off-topic Iniesta), got grounded=%v ans=%q", turn3.Grounded, turn3.Answer)
	}
}
