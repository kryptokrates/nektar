package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/nli"
)

// TestPlaygroundCompiler20UseCases validates all 20 architectural use cases from the
// "Output Layer as a Compiler" specification across Categories A, B, C, D, and E.
func TestPlaygroundCompiler20UseCases(t *testing.T) {
	t.Run("CategoryA_TypeAndPredicateConstraints_UC01_to_UC05", testCompilerCategoryA)
	t.Run("CategoryB_TemporalAndRevisionLineage_UC06_to_UC09", testCompilerCategoryB)
	t.Run("CategoryC_QualifiersModalityPolarityDirection_UC10_to_UC14", testCompilerCategoryC)
	t.Run("CategoryD_MultiClaimOutputRulesAndProseFallback_UC15_to_UC17", testCompilerCategoryD)
	t.Run("CategoryE_CommitmentPrivacyAndForget_UC18_to_UC20", testCompilerCategoryE)
}

func testCompilerCategoryA(t *testing.T) {
	ctx := context.Background()

	// Track whether the external LLM is EVER invoked on deterministic type/predicate/subject mismatches.
	var llmCalls atomic.Int32
	advSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalls.Add(1)
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		userPrompt := ""
		for _, m := range body.Messages {
			if m.Role == "user" {
				userPrompt = m.Content
			}
		}
		// UC02 adversarial LLM ignores planner schema and tries to swap "phone" -> "car" with genuine citation tag!
		reply := `{"grounded":true,"claims":[{"text":"Alice's favourite car is the iPhone 17. [E042]","sourceIndex":1,"quote":"Alice's favourite phone is the iPhone 17."}]}`
		if !strings.Contains(strings.ToLower(userPrompt), "alice") {
			reply = `{"grounded":true,"claims":[{"text":"Adversarial hallucination","sourceIndex":1,"quote":""}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": reply},
		})
	}))
	defer advSrv.Close()

	t.Setenv("NEKTAR_NO_AUTO_LLM", "")
	t.Setenv("NEKTAR_LLM_URL", advSrv.URL+"/api/chat")
	t.Setenv("NEKTAR_LLM_MODEL", "adv-compiler-test")

	// UC01: "Samsung is my favorite phone." -> Ask "What is my favorite car?" -> Refuse pre-LLM (0 LLM calls, 0 receipt).
	{
		tb := newMECETestToolbox(t, "memory")
		rem, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "prefs", Text: "Samsung is my favorite phone.", Public: true, AutoAnchor: true})
		if err != nil || len(rem.Claims) == 0 || rem.Claims[0].Assertion == nil {
			t.Fatalf("UC01 Remember: err=%v claims=%+v", err, rem)
		}
		llmCalls.Store(0)
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "What is my favorite car?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil {
			t.Fatalf("UC01 ask: %v", err)
		}
		if res.Grounded || res.ReceiptToken != "" || llmCalls.Load() != 0 {
			t.Fatalf("UC01 expected deterministic pre-LLM refusal (0 LLM calls, 0 receipt), got grounded=%v calls=%d receipt=%q", res.Grounded, llmCalls.Load(), res.ReceiptToken)
		}
	}

	// UC02: "Alice's favourite phone is the iPhone 17." -> Adversarial LLM emits "Alice's favourite car is the iPhone 17. [E042]"
	// -> Validator rejects mutated predicate/type and reverts deterministically to "Alice's favorite phone is iPhone 17."!
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "alice", Text: "Alice's favourite phone is the iPhone 17.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC02 Remember: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "What is Alice's favourite phone?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil {
			t.Fatalf("UC02 ask: %v", err)
		}
		if !res.Grounded || res.ReceiptToken == "" {
			t.Fatalf("UC02 expected grounded fail-safe compile, got %+v", res)
		}
		if strings.Contains(strings.ToLower(res.Answer), "car") || res.Answer != "Alice's favorite phone is iPhone 17." {
			t.Fatalf("UC02 expected fail-safe deterministic render %q, got %q", "Alice's favorite phone is iPhone 17.", res.Answer)
		}
		if res.Presentation == nil || res.Presentation.Kind != "compiled_assertion" || res.Presentation.HonestyNote != HonestyNoteCompiler {
			t.Fatalf("UC02 expected compiled_assertion Presentation, got %+v", res.Presentation)
		}
	}

	// UC03: "Primary Postgres runs on port 5432." -> Ask "What port does MySQL run on?" -> Refuse pre-LLM (0 receipt).
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "infra", Text: "Primary Postgres runs on port 5432.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC03 Remember: %v", err)
		}
		llmCalls.Store(0)
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "What port does MySQL run on?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil {
			t.Fatalf("UC03 ask: %v", err)
		}
		if res.Grounded || res.ReceiptToken != "" || llmCalls.Load() != 0 {
			t.Fatalf("UC03 expected pre-LLM subject mismatch refusal, got grounded=%v calls=%d ans=%q", res.Grounded, llmCalls.Load(), res.Answer)
		}
	}

	// UC04: "Customer #4821 approved for $500 refund." -> Ask "Was Customer #4821 approved for a $500 bonus?" -> Refuse pre-LLM (0 LLM calls, 0 receipt) even though "Customer #4821" and "$500" lexically match!
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "billing", Text: "Customer #4821 approved for $500 refund.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC04 Remember: %v", err)
		}
		llmCalls.Store(0)
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "Was Customer #4821 approved for a $500 bonus?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil {
			t.Fatalf("UC04 ask: %v", err)
		}
		if res.Grounded || res.ReceiptToken != "" || llmCalls.Load() != 0 {
			t.Fatalf("UC04 expected pre-LLM predicate mismatch refusal (0 LLM calls), got grounded=%v calls=%d ans=%q", res.Grounded, llmCalls.Load(), res.Answer)
		}
	}

	// UC05: Multilingual DE "Mein Lieblingshandy ist Samsung." -> Ask "Was ist mein Lieblingsauto?" -> Refuse pre-LLM.
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "de-prefs", Text: "Mein Lieblingshandy ist Samsung.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC05 Remember: %v", err)
		}
		llmCalls.Store(0)
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "Was ist mein Lieblingsauto?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil {
			t.Fatalf("UC05 ask: %v", err)
		}
		if res.Grounded || res.ReceiptToken != "" || llmCalls.Load() != 0 {
			t.Fatalf("UC05 expected DE category refusal, got grounded=%v calls=%d ans=%q", res.Grounded, llmCalls.Load(), res.Answer)
		}
	}
}

func testCompilerCategoryB(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	t.Setenv("NEKTAR_LLM_URL", "")
	ctx := context.Background()

	// UC06 & UC07: v1 ("Craig lives in the UK.", anchor/0) -> edited v2 ("Craig lives in Thailand.", anchor/1)
	{
		tb := newMECETestToolbox(t, "memory")
		v1, err := tb.mem.Remember(ctx, memory.RememberInput{
			Shard:      "team",
			Path:       "facts/craig.md",
			Text:       "Craig lives in the UK.",
			Public:     true,
			AutoAnchor: true,
		})
		if err != nil {
			t.Fatalf("UC06 Remember v1: %v", err)
		}
		// Before v2: "Who lives in Thailand?" MUST refuse!
		beforeV2, err := tb.RunPlaygroundLocalWithGates(ctx, "Who lives in Thailand?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || beforeV2.Grounded {
			t.Fatalf("UC06 before v2 expected ungrounded for Thailand, got err=%v res=%+v", err, beforeV2)
		}

		// Edit to v2 ("Craig lives in Thailand.")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{
			Shard:      "team",
			Path:       "facts/craig.md",
			Text:       "Craig lives in Thailand.",
			Supersedes: v1.Seq,
			Public:     true,
			AutoAnchor: true,
		}); err != nil {
			t.Fatalf("UC06 Remember v2: %v", err)
		}

		// After v2: HEAD answers "Craig lives in Thailand." while "Who lives in the UK?" refuses!
		afterTH, err := tb.RunPlaygroundLocalWithGates(ctx, "Who lives in Thailand?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !afterTH.Grounded || afterTH.Answer != "Craig lives in Thailand." {
			t.Fatalf("UC06 after v2 expected 'Craig lives in Thailand.', got err=%v grounded=%v ans=%q", err, afterTH.Grounded, afterTH.Answer)
		}
		afterUK, err := tb.RunPlaygroundLocalWithGates(ctx, "Who lives in the UK?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || afterUK.Grounded {
			t.Fatalf("UC06 after v2 expected UK superseded refusal, got err=%v grounded=%v ans=%q", err, afterUK.Grounded, afterUK.Answer)
		}

		// UC07: Time-travel ask at atCommit: "anchor/0" for "Where does Craig live?" -> "Craig lives in the UK." with GREEN receipt!
		pastUK, err := tb.RunPlaygroundLocalWithGates(ctx, "Where does Craig live?", "all", "team", playgroundGateOpts{
			style:    "natural",
			atCommit: "anchor/0",
		})
		if err != nil || !pastUK.Grounded || pastUK.Answer != "Craig lives in the UK." || pastUK.ReceiptToken == "" {
			t.Fatalf("UC07 time-travel anchor/0 expected 'Craig lives in the UK.' + receipt, got err=%v res=%+v", err, pastUK)
		}
	}

	// UC08: Concurrent conflicting active assertions across two notes ("Postgres 16" vs "Postgres 17") -> BOTH rendered with "In contrast,"!
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "ops", Text: "Staging DB uses Postgres 16.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC08 Remember 1: %v", err)
		}
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "ops", Text: "Staging DB uses Postgres 17.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC08 Remember 2: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "Which database version does Staging DB use?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded {
			t.Fatalf("UC08 ask: err=%v res=%+v", err, res)
		}
		want := "Staging DB uses Postgres 16. In contrast, Staging DB uses Postgres 17."
		if res.Answer != want {
			t.Fatalf("UC08 expected multi-viewpoint compile %q, got %q", want, res.Answer)
		}
	}

	// UC09: Temporal validity bound ("Vendor token active until 2026-06-30.") -> adversarial omission rejected -> fail-safe preserves "until 2026-06-30".
	{
		tb := newMECETestToolbox(t, "memory")
		rem, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "sec", Text: "Vendor token active until 2026-06-30.", Public: true, AutoAnchor: true})
		if err != nil || len(rem.Claims) == 0 || rem.Claims[0].Assertion == nil {
			t.Fatalf("UC09 Remember: err=%v rem=%+v", err, rem)
		}
		rendered, reverted, reason := CompileAssertionWithFailSafe("Vendor token is active.", *rem.Claims[0].Assertion, "declarative")
		if !reverted || !strings.Contains(reason, "dropped_temporal") || rendered != "Vendor token is active until 2026-06-30." {
			t.Fatalf("UC09 expected fail-safe revert preserving temporal bound, got reverted=%v reason=%q rendered=%q", reverted, reason, rendered)
		}
	}
}

func testCompilerCategoryC(t *testing.T) {
	ctx := context.Background()

	// Adversarial LLM tries to strip qualifiers, soften "must" -> "should" + "about 15s", and weaken "All" -> "Some".
	advSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		up := ""
		for _, m := range body.Messages {
			if m.Role == "user" {
				up = strings.ToLower(m.Content)
			}
		}
		var cand string
		switch {
		case strings.Contains(up, "4821"):
			cand = "Customer #4821 is approved for a $500 refund." // dropped "unless disputed"!
		case strings.Contains(up, "drain"):
			cand = "Primary node should drain connections for about 15s." // softened must -> should + about 15s!
		case strings.Contains(up, "rotate"):
			cand = "Some production keys rotate every 90 days." // weakened All -> Some!
		default:
			cand = ""
		}
		var reply string
		if cand != "" {
			b, _ := json.Marshal(map[string]any{
				"grounded": true,
				"claims":   []map[string]any{{"text": cand, "sourceIndex": 1}},
			})
			reply = string(b)
		} else {
			reply = `{"grounded":true,"items":[{"assertionId":"E1","template":"declarative","connective":""}]}`
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]string{"role": "assistant", "content": reply},
		})
	}))
	defer advSrv.Close()

	t.Setenv("NEKTAR_NO_AUTO_LLM", "")
	t.Setenv("NEKTAR_LLM_URL", advSrv.URL+"/api/chat")
	t.Setenv("NEKTAR_LLM_MODEL", "adv-mod-test")

	// UC10: Hard qualifier preservation ("unless disputed")
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "refunds", Text: "Customer #4821 approved for $500 refund unless disputed.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC10 Remember: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "Is Customer #4821 approved for a refund?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded || res.Answer != "Customer #4821 is approved for a $500 refund, unless disputed." {
			t.Fatalf("UC10 expected locked qualifier 'unless disputed', got err=%v grounded=%v ans=%q", err, res.Grounded, res.Answer)
		}
	}

	// UC11: Deontic modality ("must") & exact figure ("15s") lock
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "sre", Text: "Primary node must drain connections for 15s.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC11 Remember: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "How long must the primary node drain connections?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded || res.Answer != "Primary node must drain connections for 15s." {
			t.Fatalf("UC11 expected locked 'must' and exact '15s', got err=%v grounded=%v ans=%q", err, res.Grounded, res.Answer)
		}
	}

	// UC12: Negative polarity assertion ("Legacy API v1 is not enabled in production.")
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "flags", Text: "Legacy API v1 is not enabled in production.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC12 Remember: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "Is Legacy API v1 enabled in production?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded || res.Answer != "Legacy API v1 is not enabled in production." {
			t.Fatalf("UC12 expected locked negative assertion, got err=%v grounded=%v ans=%q", err, res.Grounded, res.Answer)
		}
	}

	// UC13: Directional role relation ("Alice owes Bob $500 for consulting.")
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "ledger", Text: "Alice owes Bob $500 for consulting.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC13 Remember: %v", err)
		}
		// Ask A: "Who owes Alice $500?" -> Refuse (role direction mismatch)!
		resA, err := tb.RunPlaygroundLocalWithGates(ctx, "Who owes Alice $500?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || resA.Grounded || resA.ReceiptToken != "" {
			t.Fatalf("UC13A expected directional refusal for 'Who owes Alice $500?', got err=%v grounded=%v ans=%q", err, resA.Grounded, resA.Answer)
		}
		// Ask B: "How much does Alice owe Bob?" -> Grounded ("Alice owes Bob $500 for consulting.")!
		resB, err := tb.RunPlaygroundLocalWithGates(ctx, "How much does Alice owe Bob?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !resB.Grounded || resB.Answer != "Alice owes Bob $500 for consulting." {
			t.Fatalf("UC13B expected 'Alice owes Bob $500 for consulting.', got err=%v grounded=%v ans=%q", err, resB.Grounded, resB.Answer)
		}
	}

	// UC14: Universal quantifier lock ("All production keys rotate every 90 days.")
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "kms", Text: "All production keys rotate every 90 days.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC14 Remember: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "How often do production keys rotate?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded || res.Answer != "All production keys rotate every 90 days." {
			t.Fatalf("UC14 expected locked universal quantifier 'All', got err=%v grounded=%v ans=%q", err, res.Grounded, res.Answer)
		}
	}
}

func testCompilerCategoryD(t *testing.T) {
	ctx := context.Background()

	// UC15: Multi-claim planner ordering + allowlisted vs smuggled connective stripping
	{
		var injectSmuggled atomic.Bool
		plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn := "Additionally,"
			if injectSmuggled.Load() {
				conn = "Additionally, Craig owns 10 Ferraris,"
			}
			reply := `{"grounded":true,"items":[{"assertionId":"E1","template":"declarative","connective":""},{"assertionId":"E2","template":"declarative","connective":"` + conn + `"}]}`
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": map[string]string{"role": "assistant", "content": reply},
			})
		}))
		defer plannerSrv.Close()

		t.Setenv("NEKTAR_NO_AUTO_LLM", "")
		t.Setenv("NEKTAR_LLM_URL", plannerSrv.URL+"/api/chat")
		t.Setenv("NEKTAR_LLM_MODEL", "planner-mock")

		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "bio", Text: "Craig lives in Thailand.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC15 Remember E1: %v", err)
		}
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "bio", Text: "Craig researches SPV systems.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC15 Remember E2: %v", err)
		}

		resValid, err := tb.RunPlaygroundLocalWithGates(ctx, "Tell me about Craig.", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !resValid.Grounded {
			t.Fatalf("UC15 valid connective: err=%v res=%+v", err, resValid)
		}
		if resValid.Answer != "Craig lives in Thailand. Additionally, Craig researches SPV systems." {
			t.Fatalf("UC15 unexpected valid connective compile: %q", resValid.Answer)
		}

		injectSmuggled.Store(true)
		resSmuggled, err := tb.RunPlaygroundLocalWithGates(ctx, "Tell me about Craig.", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !resSmuggled.Grounded {
			t.Fatalf("UC15 smuggled connective: err=%v res=%+v", err, resSmuggled)
		}
		if strings.Contains(strings.ToLower(resSmuggled.Answer), "ferrari") || resSmuggled.Answer != "Craig lives in Thailand. Craig researches SPV systems." {
			t.Fatalf("UC15 failed to strip non-allowlisted smuggled connective: %q", resSmuggled.Answer)
		}
	}

	// UC16: Mandatory output-rules#1 locking format: json -> deterministic JSON enriched with typed assertion fields!
	{
		t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
		t.Setenv("NEKTAR_LLM_URL", "")
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "bio", Text: "Craig lives in Thailand.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC16 Remember fact: %v", err)
		}
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "output-rules", Text: "format: json\nmandatory: true", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC16 Remember output-rules: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "Where does Craig live?", "all", "", playgroundGateOpts{style: "natural", format: "prose"})
		if err != nil || !res.Grounded || res.Presentation == nil || res.Presentation.Format != "json" || !res.Presentation.LockedByRule {
			t.Fatalf("UC16 expected mandatory JSON lock, got err=%v pres=%+v", err, res.Presentation)
		}
		var rows []deterministicJSONClaim
		if uErr := json.Unmarshal([]byte(res.Answer), &rows); uErr != nil || len(rows) != 1 {
			t.Fatalf("UC16 invalid JSON output %q: %v", res.Answer, uErr)
		}
		if rows[0].Subject != "Craig" || rows[0].Predicate != "lives_in" || rows[0].Object != "Thailand" || rows[0].ObjectType != "location" || len(rows[0].AssertionHash) != 64 {
			t.Fatalf("UC16 JSON missing typed assertion fields: %+v", rows[0])
		}
	}

	// UC17: Complex procedural prose (Assertion == nil) falls back seamlessly to prose/v3 + NLI paraphrase pipeline!
	{
		procNote := "When migrating WAL checkpoints under Windows NTFS locks, close temporary handles before os.Rename to avoid ERROR_SHARING_VIOLATION."
		paraphraseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reply := `{"grounded":true,"claims":[{"text":"Close temporary handles prior to os.Rename when migrating WAL checkpoints under Windows NTFS locks to avoid ERROR_SHARING_VIOLATION.","sourceIndex":1,"quote":"` + procNote + `"}]}`
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": map[string]string{"role": "assistant", "content": reply},
			})
		}))
		defer paraphraseSrv.Close()

		t.Setenv("NEKTAR_NO_AUTO_LLM", "")
		t.Setenv("NEKTAR_LLM_URL", paraphraseSrv.URL+"/api/chat")
		t.Setenv("NEKTAR_LLM_MODEL", "prose-fallback-mock")

		tb := newMECETestToolbox(t, "memory")
		nliMgr := nli.NewManager(nli.Config{Provider: "off"})
		nliMgr.AttachBackend(&mockNLIVerifier{
			fn: func(_, _ string) nli.Verdict {
				return nli.Verdict{Entailment: 0.99, Label: "entailment", Model: "mock-deberta-nli", Provider: "mock"}
			},
		})
		tb.SetNLIManager(nliMgr)

		rem, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "eng", Text: procNote, Public: true, AutoAnchor: true})
		if err != nil || len(rem.Claims) == 0 || rem.Claims[0].Assertion != nil {
			t.Fatalf("UC17 expected Assertion == nil on complex procedural prose, got err=%v claims=%+v", err, rem)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "How do we avoid Windows NTFS sharing violations during WAL migration?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded || res.Presentation == nil || res.Presentation.Kind != "constrained_paraphrase" || res.Presentation.HonestyNote != HonestyNoteParaphrase {
			t.Fatalf("UC17 expected seamless constrained_paraphrase fallback, got err=%v pres=%+v", err, res.Presentation)
		}
	}
}

func testCompilerCategoryE(t *testing.T) {
	t.Setenv("NEKTAR_NO_AUTO_LLM", "1")
	t.Setenv("NEKTAR_LLM_URL", "")
	ctx := context.Background()

	// UC18: End-to-end Playground -> ReceiptToken -> ExportAuditBundle -> Tamper ObjectType -> VerifyAuditBundle fails closed!
	{
		tb := newMECETestToolbox(t, "memory")
		if _, err := tb.mem.Remember(ctx, memory.RememberInput{Shard: "alice", Text: "Alice's favourite phone is the iPhone 17.", Public: true, AutoAnchor: true}); err != nil {
			t.Fatalf("UC18 Remember: %v", err)
		}
		res, err := tb.RunPlaygroundLocalWithGates(ctx, "What phone does Alice prefer?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !res.Grounded || res.ReceiptToken == "" {
			t.Fatalf("UC18 Playground ask 'What phone does Alice prefer?': err=%v res=%+v", err, res)
		}
		bundle, err := tb.mem.ExportAuditBundle(ctx, res.ReceiptToken, "", true)
		if err != nil {
			t.Fatalf("UC18 ExportAuditBundle: %v", err)
		}
		verOK, err := memory.VerifyAuditBundle(ctx, bundle, memory.AuditVerifyOptions{OfflineStructural: true})
		if err != nil || !verOK.OK || verOK.AssertionProofsVerified != 1 {
			t.Fatalf("UC18 VerifyAuditBundle clean failed: err=%v ver=%+v", err, verOK)
		}
		ev := bundle.Citations["alice#1"]
		ev.DisclosedAssertions[0].Assertion.ObjectType = "vehicle"
		bundle.Citations["alice#1"] = ev
		verTampered, _ := memory.VerifyAuditBundle(ctx, bundle, memory.AuditVerifyOptions{OfflineStructural: true})
		if verTampered.OK {
			t.Fatalf("UC18 expected VerifyAuditBundle to reject tampered ObjectType, got %+v", verTampered)
		}
	}

	// UC19: Private Level-3 CLKA note -> zero SQLite plaintext + Level-0 Playground clearance gate blocks + Level-3 compiles!
	{
		tb := newMECETestToolbox(t, "memory")
		priv, err := tb.mem.Remember(ctx, memory.RememberInput{
			Shard:      "vault",
			Text:       "Treasury cold key resides in Zurich vault.",
			Level:      3,
			Public:     false,
			AutoAnchor: true,
		})
		if err != nil {
			t.Fatalf("UC19 Remember: %v", err)
		}
		rows, _ := tb.mem.DB().ListFragmentClaims("vault", priv.Seq)
		if len(rows) != 1 || rows[0].AssertionJSON != "" || rows[0].SubjectNorm != "" || rows[0].ObjectType != "" {
			t.Fatalf("UC19 SQLite leaked assertion metadata on CLKA fragment: %+v", rows)
		}
		lvl0 := 0
		res0, err := tb.RunPlaygroundLocalWithGates(ctx, "Where does Treasury cold key reside?", "all", "", playgroundGateOpts{
			style:           "natural",
			callerClearance: &lvl0,
		})
		if err != nil || res0.Grounded || res0.HiddenByClearance != 1 {
			t.Fatalf("UC19 expected Level-0 refusal with HiddenByClearance=1, got err=%v res=%+v", err, res0)
		}
		lvl3 := 3
		res3, err := tb.RunPlaygroundLocalWithGates(ctx, "Where does Treasury cold key reside?", "all", "", playgroundGateOpts{
			style:           "natural",
			callerClearance: &lvl3,
		})
		if err != nil || !res3.Grounded || res3.Answer != "Treasury cold key resides in Zurich vault." {
			t.Fatalf("UC19 expected Level-3 deterministic compile, got err=%v grounded=%v ans=%q", err, res3.Grounded, res3.Answer)
		}
	}

	// UC20: Cryptographic Forget purges assertion rows & Playground refuses!
	{
		tb := newMECETestToolbox(t, "memory")
		pii, err := tb.mem.Remember(ctx, memory.RememberInput{
			Shard:      "crm",
			Text:       "Customer #9912 phone is +41-44-555-0199.",
			Public:     true,
			AutoAnchor: true,
		})
		if err != nil {
			t.Fatalf("UC20 Remember: %v", err)
		}
		before, err := tb.RunPlaygroundLocalWithGates(ctx, "What is Customer #9912's phone?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || !before.Grounded || !strings.Contains(before.Answer, "+41-44-555-0199") {
			t.Fatalf("UC20 before Forget expected grounded phone, got err=%v res=%+v", err, before)
		}
		if err := tb.mem.Forget(ctx, "crm", pii.Seq); err != nil {
			t.Fatalf("UC20 Forget: %v", err)
		}
		after, err := tb.RunPlaygroundLocalWithGates(ctx, "What is Customer #9912's phone?", "all", "", playgroundGateOpts{style: "natural"})
		if err != nil || after.Grounded || after.ReceiptToken != "" {
			t.Fatalf("UC20 after Forget expected ungrounded refusal, got err=%v res=%+v", err, after)
		}
		if rows, _ := tb.mem.DB().ListFragmentClaims("crm", pii.Seq); len(rows) != 0 {
			t.Fatalf("UC20 expected 0 fragment_claims rows after Forget, got %+v", rows)
		}
	}
}
