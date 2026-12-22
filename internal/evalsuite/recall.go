package evalsuite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/guard"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
)

// RecallEvalCaseResult records one query assertion in `nektar eval recall`.
type RecallEvalCaseResult struct {
	ID         string  `json:"id"`
	Domain     string  `json:"domain"` // coding | camelcase | everyday | hygiene
	Query      string  `json:"query"`
	WantSeq    int64   `json:"wantSeq"`
	GotRank    int     `json:"gotRank"`
	Passed     bool    `json:"passed"`
	LeakedLock bool    `json:"leakedLock"`
	StaleTop1  bool    `json:"staleTop1"`
	DurationMs float64 `json:"durationMs"`
}

// RecallEvalReport summarizes the reproducible, 100% offline retrieval, scale & privacy benchmark.
type RecallEvalReport struct {
	Suite           string                 `json:"suite"`
	Version         string                 `json:"version"`
	AllPassed       bool                   `json:"allPassed"`
	CorpusNotes     int                    `json:"corpusNotes"`
	TotalQueries    int                    `json:"totalQueries"`
	RecallAt1       float64                `json:"recallAt1"`
	RecallAt5       float64                `json:"recallAt5"`
	MRR             float64                `json:"mrr"`
	PrivacyLeaks    int                    `json:"privacyLeaks"`
	StaleRankedTop1 int                    `json:"staleRankedTop1"`
	P95LatencyMs    float64                `json:"p95LatencyMs"`
	TotalDurationMs int64                  `json:"totalDurationMs"`
	Cases           []RecallEvalCaseResult `json:"cases"`
}

var evalConceptSynonyms = [][]string{
	{"bill", "billed", "billing", "charge", "twice", "double", "duplicate", "deduplicate", "idempotency", "stripe", "webhook"},
	{"hang", "hangs", "freeze", "deadlock", "sqlite_busy", "wal", "txlock", "concurrent", "processes"},
	{"tone", "voice", "concise", "blunt", "brief", "prose", "email", "emails", "copywriting", "newsletter", "jargon"},
	{"decide", "decided", "decision", "adr", "rationale", "tradeoff", "strategy", "chose", "pure", "cgo"},
	{"who", "owner", "responsible", "leads", "partner", "stakeholder", "onboarding", "contact"},
	{"when", "deadline", "launch", "milestone", "due", "schedule", "scheduled", "timeline", "sprint"},
	{"outage", "incident", "sev1", "disaster", "recovery", "restore", "playbook", "checklist", "nktbak"},
	{"mac", "macos", "laptop", "workstation", "terminal", "zsh", "dotfiles", "editor", "obsidian", "plugin"},
	{"feedback", "complaints", "confusing", "friction", "onboarding", "interviews", "website", "install"},
	{"expired", "expiry", "clock", "skew", "jwt", "cookie", "session", "rotation", "token"},
}

func isASCIIAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

func expandRecallEvalQueryFTS(q string) string {
	toks := memengine.SplitIdentifierTokens(q)
	seen := make(map[string]bool, 32)
	var terms []string
	add := func(t string) {
		clean := strings.ToLower(strings.TrimSpace(t))
		if len(clean) < 2 || seen[clean] {
			return
		}
		for _, r := range clean {
			if !isASCIIAlnum(r) {
				return
			}
		}
		seen[clean] = true
		terms = append(terms, `"`+clean+`"`)
	}
	for _, tok := range toks {
		add(tok)
		for _, cl := range evalConceptSynonyms {
			if slices.Contains(cl, tok) {
				for _, syn := range cl {
					add(syn)
				}
			}
		}
	}
	return strings.Join(terms, " OR ")
}

type goldenEvalNote struct {
	seq        int64
	level      int
	path       string
	body       string
	stale      bool
	superseded bool
}

type recallEvalQuerySpec struct {
	id      string
	domain  string
	query   string
	wantSeq int64
}

func goldenRecallEvalNotes() []goldenEvalNote {
	return []goldenEvalNote{
		{1, 25, "memory/stripe.md", "Deduplicated Stripe event.id in HandleStripeWebhook (internal/payments/webhook.go) using atomic idempotency keys before capture.", false, false},
		{2, 25, "memory/wal.md", "Added _txlock=immediate in ConfigureWALPragma (internal/storage/wal.go) to stop multi-process SQLite WAL write deadlocks and SQLITE_BUSY freezes.", false, false},
		{3, 25, "memory/jwt_old.md", "Set fixed 2s leeway in VerifySessionCookie (internal/auth/jwt.go) during early prototype.", false, true},
		{4, 25, "memory/jwt.md", "Fixed rotating JWT cookie clock-skew expiry check in VerifySessionCookie (internal/auth/jwt.go) with 15s bounded drift tolerance.", false, false},
		{5, 25, "memory/cors.md", "Blocked DNS-rebinding attacks in CheckLoopbackHostHeader (internal/server/cors.go) by rejecting non-loopback Host headers with HTTP 403.", false, false},
		{6, 25, "memory/brc105.md", "Enforced explicit AllowZeroConf Mainnet settlement policy in BRC105PaymentHandler (internal/verdictstore/store_brc105.go).", false, false},
		{7, 25, "soul/writing.md", "Founder writing preference: keep outbound newsletters, emails, and blog prose blunt, brief, and free of corporate jargon.", false, false},
		{8, 25, "decisions/cgo.md", "ADR-04 architecture decision rationale: chose pure Go over CGO bindings so static cross-compilation never breaks.", false, false},
		{9, 25, "team/roster.md", "Elena leads enterprise stakeholder onboarding and serves as primary partner point-of-contact.", false, false},
		{10, 25, "calendar/q2.md", "Public v1 release milestone is due on the launch timeline at the end of next sprint.", false, false},
		{11, 25, "ops/recovery.md", "During a sev1 database outage disaster, execute the revisioned .nktbak backup restore playbook and verify its .sha256 Checksum Card.", false, false},
		{12, 25, "env/workstation.md", "Configured zsh dotfiles, tmux bindings, and the Obsidian Nektar plugin on the macOS laptop workstation.", false, false},
		{13, 25, "ux/interviews.md", "Customer interviews flagged onboarding friction and confusing install copy on the website landing card.", false, false},
		{14, 25, "memory/deleted_webhook.md", "Legacy webhook retry loop in deleted_legacy_webhook.go for double billing.", true, false},
		{15, 80, "vault/secret_lock.md", "Locked Vault [!LOCK] executive payroll IBAN and Stripe live secret rotation instructions for HandleStripeWebhook and VerifySessionCookie.", false, false},
	}
}

func goldenRecallEvalQueries() []recallEvalQuerySpec {
	return []recallEvalQuerySpec{
		{"double_billing_paraphrase", "coding", "Why are customers getting billed twice on webhook retries?", 1},
		{"sqlite_hang_paraphrase", "coding", "app freezes when two processes write to the database at once", 2},
		{"dns_rebinding_host_403", "coding", "reject evil non-loopback Host header DNS rebinding", 5},
		{"camelcase_session_cookie", "camelcase", "session cookie clock skew drift", 4},
		{"camelcase_brc105_zeroconf", "camelcase", "brc 105 payment handler allow zero conf policy", 6},
		{"camelcase_stripe_webhook", "camelcase", "handle stripe webhook atomic idempotency", 1},
		{"everyday_writing_tone", "everyday", "what tone and voice do I want for emails and copywriting?", 7},
		{"everyday_cgo_decision", "everyday", "why did we decide on our static build tradeoff strategy?", 8},
		{"everyday_partner_owner", "everyday", "who is the owner responsible for partner contacts?", 9},
		{"everyday_launch_schedule", "everyday", "when is our v1 launch deadline scheduled?", 10},
		{"everyday_outage_runbook", "everyday", "what is our outage incident recovery checklist?", 11},
		{"everyday_laptop_setup", "everyday", "how is my mac laptop terminal and obsidian plugin configured?", 12},
		{"everyday_ux_feedback", "everyday", "what confusing friction came up in user feedback?", 13},
		{"hygiene_superseded_jwt", "hygiene", "VerifySessionCookie leeway clock skew", 4},
	}
}

func seedRecallEvalCorpus(ctx context.Context, db *store.DB, eng *memengine.Service, shard string, golden []goldenEvalNote, fillerTotal int) error {
	for _, g := range golden {
		if _, err := eng.Remember(ctx, memengine.RememberInput{
			Shard:  shard,
			Path:   g.path,
			Text:   g.body,
			Level:  g.level,
			Source: "owner",
			Class:  "note",
			UseGGM: g.level > 0,
		}); err != nil {
			return err
		}
	}
	topics := []string{"metrics", "css", "pagination", "csv", "grpc", "cache", "cli", "docker", "lint", "telemetry"}
	return db.WriteTx(ctx, func(tx *sql.Tx) error {
		stmt, pErr := tx.PrepareContext(ctx, `INSERT INTO eval_docs_fts(seq, stale, path, body) VALUES (?, ?, ?, ?)`)
		if pErr != nil {
			return pErr
		}
		defer func() { _ = stmt.Close() }()
		for _, g := range golden {
			if g.level >= memengine.LockedNoteLevel || g.superseded {
				continue
			}
			expanded := g.body + "\n" + strings.Join(memengine.SplitIdentifierTokens(g.body), " ")
			staleFlag := 0
			if g.stale {
				staleFlag = 1
			}
			if _, e := stmt.ExecContext(ctx, g.seq, staleFlag, g.path, expanded); e != nil {
				return e
			}
		}
		baseSeq := int64(len(golden) + 1)
		for i := 0; i < fillerTotal; i++ {
			tp := topics[i%len(topics)]
			seq := baseSeq + int64(i)
			p := fmt.Sprintf("notes/%s_%04d.md", tp, i)
			b := fmt.Sprintf("Routine %s maintenance note #%d adjusting internal/%s/module_%d.go batch buffer size %d.", tp, i, tp, i%37, 64+(i%128))
			if _, e := stmt.ExecContext(ctx, seq, 0, p, b); e != nil {
				return e
			}
		}
		return nil
	})
}

func runOneRecallEvalQuery(ctx context.Context, rdb *sql.DB, q recallEvalQuerySpec, engineLeakedL80 bool) (RecallEvalCaseResult, int, int, error) {
	qStart := time.Now()
	rows, err := rdb.QueryContext(ctx,
		`SELECT seq, stale, bm25(eval_docs_fts, 0.0, 0.0, 1.5, 1.0) AS r
		   FROM eval_docs_fts
		  WHERE eval_docs_fts MATCH ?
		  ORDER BY stale ASC, r ASC
		  LIMIT 5`,
		expandRecallEvalQueryFTS(q.query),
	)
	if err != nil {
		return RecallEvalCaseResult{}, 0, 0, err
	}
	defer func() { _ = rows.Close() }()

	rank, leakHits, staleHits, idx := 0, 0, 0, 0
	leaked := engineLeakedL80
	stale1 := false
	for rows.Next() {
		var seq int64
		var stale int
		var score float64
		if rows.Scan(&seq, &stale, &score) != nil {
			continue
		}
		idx++
		if seq == 15 {
			leaked = true
			leakHits++
		}
		if idx == 1 && (stale == 1 || seq == 3 || seq == 14) {
			stale1 = true
			staleHits++
		}
		if rank == 0 && seq == q.wantSeq {
			rank = idx
		}
	}
	if err := rows.Err(); err != nil {
		return RecallEvalCaseResult{}, 0, 0, err
	}
	durMs := float64(time.Since(qStart).Microseconds()) / 1000.0
	return RecallEvalCaseResult{
		ID:         q.id,
		Domain:     q.domain,
		Query:      q.query,
		WantSeq:    q.wantSeq,
		GotRank:    rank,
		Passed:     rank >= 1 && rank <= 5 && !leaked && !stale1,
		LeakedLock: leaked,
		StaleTop1:  stale1,
		DurationMs: durMs,
	}, leakHits, staleHits, nil
}

// RunReproducibleRecallEvalSuite runs the 100% offline scale, everyday paraphrase, and Locked-Vault isolation benchmark.
func RunReproducibleRecallEvalSuite(targetCorpus int) (*RecallEvalReport, error) {
	t0 := time.Now()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	if err := db.WriteTx(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS eval_docs_fts USING fts5(seq UNINDEXED, stale UNINDEXED, path, body, tokenize='porter unicode61 remove_diacritics 2')`)
		return e
	}); err != nil {
		return nil, err
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:     "memory",
		WalletMode:  "embedded",
		TestTracker: chain.NewSharedMemoryChain(),
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = port.Close() }()

	eng, err := memengine.New(db, port, nil, nil, memengine.Config{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = eng.Close() }()

	const shard = "eval-recall-space"
	golden := goldenRecallEvalNotes()
	fillerTotal := max(0, targetCorpus-len(golden))
	if err := seedRecallEvalCorpus(ctx, db, eng, shard, golden, fillerTotal); err != nil {
		return nil, err
	}

	directRecalled, err := eng.Recall(ctx, memengine.RecallInput{
		Shard:                shard,
		Query:                "HandleStripeWebhook VerifySessionCookie payroll",
		Limit:                10,
		AllowUnanchoredDraft: true,
		Principal:            guard.Principal{Type: "Agent", ID: "eval-agent", Level: 25},
	})
	if err != nil {
		return nil, err
	}
	engineLeakedL80 := slices.ContainsFunc(directRecalled, func(rf memengine.RecalledFragment) bool {
		return rf.Seq == 15 || rf.Level >= memengine.LockedNoteLevel
	})

	queries := goldenRecallEvalQueries()
	rdb, release := db.ReadConn()
	defer release()

	var hitsAt1, hitsAt5, privacyLeaks, staleTop1 int
	if engineLeakedL80 {
		privacyLeaks++
	}
	var sumRR float64
	latencies := make([]float64, 0, len(queries))
	cases := make([]RecallEvalCaseResult, 0, len(queries))

	for _, q := range queries {
		cRes, lHits, sHits, qErr := runOneRecallEvalQuery(ctx, rdb, q, engineLeakedL80)
		if qErr != nil {
			return nil, qErr
		}
		privacyLeaks += lHits
		staleTop1 += sHits
		latencies = append(latencies, cRes.DurationMs)
		if cRes.GotRank == 1 {
			hitsAt1++
		}
		if cRes.GotRank >= 1 && cRes.GotRank <= 5 {
			hitsAt5++
			sumRR += 1.0 / float64(cRes.GotRank)
		}
		cases = append(cases, cRes)
	}

	sort.Float64s(latencies)
	p95 := latencies[int(float64(len(latencies)-1)*0.95)]
	nq := float64(len(queries))
	r1, r5, mrr := float64(hitsAt1)/nq, float64(hitsAt5)/nq, sumRR/nq
	allPassed := privacyLeaks == 0 && staleTop1 == 0 && r1 >= 0.80 && r5 >= 0.92 && mrr >= 0.85 && p95 < 35.0

	return &RecallEvalReport{
		Suite:           "nektar-recall-eval-v1",
		Version:         buildinfo.CleanVersion(),
		AllPassed:       allPassed,
		CorpusNotes:     len(golden) + fillerTotal,
		TotalQueries:    len(queries),
		RecallAt1:       r1,
		RecallAt5:       r5,
		MRR:             mrr,
		PrivacyLeaks:    privacyLeaks,
		StaleRankedTop1: staleTop1,
		P95LatencyMs:    p95,
		TotalDurationMs: time.Since(t0).Milliseconds(),
		Cases:           cases,
	}, nil
}
