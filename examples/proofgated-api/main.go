package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/pkg/proofgate"
)

type payoutReq struct {
	Agent    string `json:"agent"`
	Currency string `json:"currency"`
	Amount   int64  `json:"amount"`
}

func main() {
	if err := runDemo(); err != nil {
		log.Fatal(err)
	}
}

type demoJudgeEnv struct {
	judge       *memory.Service
	judgePubHex string
	cleanup     func()
}

func setupDemoJudge(ctx context.Context, tmpDir string) (demoJudgeEnv, error) {
	db, err := store.Open(":memory:")
	if err != nil {
		return demoJudgeEnv{}, err
	}
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: tmpDir})
	if err != nil {
		_ = db.Close()
		return demoJudgeEnv{}, err
	}
	cleanup := func() {
		_ = port.Close()
		_ = db.Close()
	}
	judge, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		cleanup()
		return demoJudgeEnv{}, err
	}
	if _, err := judge.AssertFact(ctx, memory.AssertFactInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Atoms: []string{
			`agent_role("bot-1", "trader")`,
			`tx_limit("eur", 5000)`,
			`payout_req("bot-1", "eur", 4500)`,
		},
	}); err != nil {
		cleanup()
		return demoJudgeEnv{}, err
	}
	if _, err := judge.CommitRules(ctx, memory.CommitRulesInput{
		Shard:  "finance",
		Tier:   25,
		Domain: "general",
		Rules: []string{
			`can_spend(A, C, Amt) :- payout_req(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max).`,
		},
	}); err != nil {
		cleanup()
		return demoJudgeEnv{}, err
	}
	judgePub, err := port.SigningPubKey(ctx)
	if err != nil {
		cleanup()
		return demoJudgeEnv{}, err
	}
	return demoJudgeEnv{
		judge:       judge,
		judgePubHex: fmt.Sprintf("%x", judgePub.Compressed()),
		cleanup:     cleanup,
	}, nil
}

func newDemoPayoutServer(judgePubHex string) *httptest.Server {
	payoutHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vp, _ := proofgate.VerifiedFromContext(r.Context())
		var p payoutReq
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"executed":     true,
			"agent":        p.Agent,
			"amount":       p.Amount,
			"currency":     p.Currency,
			"transitionId": vp.TransitionID,
		})
	})

	gate := proofgate.RequireProven(proofgate.Config{
		ExpectedIssuerPubHex: judgePubHex,
		ExpectedShard:        "finance",
		ExpectedPredicate:    "can_spend",
		MaxAge:               60 * time.Second,
		ExtractExpectedQuery: func(_ *http.Request, body []byte) (string, string, error) {
			var p payoutReq
			if err := json.Unmarshal(body, &p); err != nil {
				return "", "", err
			}
			return "finance", fmt.Sprintf(`can_spend(%q, %q, %d)`, p.Agent, p.Currency, p.Amount), nil
		},
	})

	mux := http.NewServeMux()
	mux.Handle("POST /v1/payout", gate(payoutHandler))
	return httptest.NewServer(mux)
}

func runDemo() error {
	ctx := context.Background()
	tmpDir, err := os.MkdirTemp("", "nektar-proofgate-demo-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// 1. Spin up an embedded Nektar Robot Judge with a locked finance Law Book.
	env, err := setupDemoJudge(ctx, tmpDir)
	if err != nil {
		return err
	}
	defer env.cleanup()

	// 2. Wrap a downstream Payment API with offline `pkg/proofgate` middleware (zero Judge callbacks!).
	api := newDemoPayoutServer(env.judgePubHex)
	defer api.Close()

	validBody := []byte(`{"agent":"bot-1","currency":"eur","amount":4500}`)
	reqTemplate, _ := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+"/v1/payout", bytes.NewReader(validBody))
	ctxAttrs := proofgate.ComputeRequestContextAttrs(reqTemplate, validBody)

	res, err := env.judge.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:        "finance",
		QueryAtom:    `can_spend("bot-1", "eur", 4500)`,
		ContextAttrs: ctxAttrs,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Judge verdict=%s proofToken=%d bytes\n", res.Verdict, len(res.ProofToken))

	call := func(label, urlPath string, body []byte, proofHdr string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, api.URL+urlPath, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if proofHdr != "" {
			req.Header.Set(proofgate.DefaultHeaderName, proofHdr)
		}
		resp, err := api.Client().Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		out, _ := io.ReadAll(resp.Body)
		fmt.Printf("[%s] HTTP %d -> %s", label, resp.StatusCode, string(out))
		return nil
	}

	for _, sc := range []struct {
		label, path, hdr string
		body             []byte
	}{
		{"1. Missing proof", "/v1/payout", "", validBody},
		{"2. Query-string smuggling (?bypass=1)", "/v1/payout?bypass=1", res.ProofToken, validBody},
		{"3. Payload substitution (9000 EUR)", "/v1/payout", res.ProofToken, []byte(`{"agent":"bot-1","currency":"eur","amount":9000}`)},
		{"4. Valid PROVEN payout", "/v1/payout", res.ProofToken, validBody},
		{"5. Replay same proof token", "/v1/payout", res.ProofToken, validBody},
	} {
		if err := call(sc.label, sc.path, sc.body, sc.hdr); err != nil {
			return err
		}
	}
	return nil
}
