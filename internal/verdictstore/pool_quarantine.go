package verdictstore

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	ngguard "github.com/kryptokrates/nektar-core/guard"
	"github.com/lightwebinc/bcommon/guard"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

const (
	CommunityPoolShard             = "community-md-pool"
	kvPoolSubmissions              = "verdictstore:pool:submissions:v1"
	kvPoolUsedEndorseTxIDs         = "verdictstore:pool:used_txids:v1"
	DefaultPoolMinUniquePayers     = 3
	DefaultPoolMinSettledSats      = 75
	DefaultPoolMinEndorsementSats  = 25
)

var poolBasePublicBans = []string{
	`forbid_ingest_md(F) :- poison_flagged(F).`,
	`forbid_ingest_md(F) :- contains_prompt_injection(F).`,
	`forbid_ingest_md(F) :- contains_unharvested_secret(F).`,
	`forbid_ingest_md(F) :- tries_to_override_boundary(F).`,
	`forbid_ingest_md(F) :- self_tip_detected(F).`,
	`forbid_ingest_md(F) :- md_author(F, W), revoked_wallet(W).`,
}

var poolPromotionRules = []string{
	`allow_quarantine_preview(F) :- md_submitted(F), md_clean_scan(F, "pass"), !forbid_ingest_md(F).`,
	`allow_ingest_md(Agent, F) :- req_pool_eval(Agent, F), md_submitted(F), md_author(F, W), wallet_registered(W), md_clean_scan(F, "pass"), pool_sats_ok(F), pool_payers_ok(F), !forbid_ingest_md(F).`,
}

// SubmitPoolNoteInput submits a candidate Markdown / Brain-Pack note into the anti-poisoning quarantine pool.
type SubmitPoolNoteInput struct {
	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	AuthorPubHex string `json:"authorPubHex"`
	Markdown     string `json:"markdown"`
}

// EndorsePoolNoteInput records an SPV-verified BSV micropayment endorsement from an independent paying wallet.
type EndorsePoolNoteInput struct {
	SubmissionID   string `json:"submissionId"`
	PayerPubHex    string `json:"payerPubHex"`
	PayerSigHex    string `json:"payerSigHex,omitempty"`
	PaymentBeefHex string `json:"paymentBeefHex"`
}

// ComputePoolEndorsementDigest computes the 32-byte digest signed by PayerPubHex binding (submissionID, txID).
func ComputePoolEndorsementDigest(submissionID, txID string) []byte {
	msg := "nektar:pool-endorse:v1\x00" + strings.ToLower(strings.TrimSpace(submissionID)) + "\x00" + strings.ToLower(strings.TrimSpace(txID))
	return core.DSHA256([]byte(msg))
}

func extractFirstInputCompressedPubKey(tx *transaction.Transaction) ([]byte, bool) {
	for _, in := range tx.Inputs {
		if in == nil || in.UnlockingScript == nil {
			continue
		}
		raw := []byte(*in.UnlockingScript)
		if len(raw) >= 34 && raw[len(raw)-34] == 33 && (raw[len(raw)-33] == 0x02 || raw[len(raw)-33] == 0x03) {
			cand := raw[len(raw)-33:]
			if _, pubBytes, err := core.ParseStrictCompressedPubKey(hex.EncodeToString(cand)); err == nil {
				return pubBytes, true
			}
		}
	}
	return nil, false
}

// CommunityPoolSubmission tracks a quarantined community Brain-Pack note and its settled multi-payer BSV endorsements.
type CommunityPoolSubmission struct {
	ID              string   `json:"id"`
	Title           string   `json:"title,omitempty"`
	AuthorPubHex    string   `json:"authorPubHex"`
	AuthorPKHHex    string   `json:"authorPkhHex"`
	QuarantinePath  string   `json:"quarantinePath"`
	Markdown        string   `json:"markdown"`
	ContentSHA256   string   `json:"contentSha256"`
	CleanScan       bool     `json:"cleanScan"`
	BanReasons      []string `json:"banReasons,omitempty"`
	SettledSats     uint64   `json:"settledSats"`
	UniquePayerPKHs []string `json:"uniquePayerPkhs,omitempty"`
	EndorsementTxIDs []string `json:"endorsementTxIds,omitempty"`
	SelfTipDetected bool     `json:"selfTipDetected,omitempty"`
	Status          string   `json:"status"` // "quarantined" | "promoted" | "blocked"
	LastVerdict     string   `json:"lastVerdict,omitempty"`
	ReceiptToken    string   `json:"receiptToken,omitempty"`
	SubmittedAt     int64    `json:"submittedAt"`
}

// CommunityPoolEvalResult returns the deterministic Mangle verdict + nektarr1.* receipt for quarantine promotion.
type CommunityPoolEvalResult struct {
	Submission   CommunityPoolSubmission `json:"submission"`
	Verdict      string                  `json:"verdict"`
	ReceiptToken string                  `json:"receiptToken,omitempty"`
	Promoted     bool                    `json:"promoted"`
	Reason       string                  `json:"reason,omitempty"`
}

func (s *Store) ensureCommunityPoolInitialized(ctx context.Context) error {
	if s.mem.HasAllShardRulesAtTier(ctx, CommunityPoolShard, 0, poolBasePublicBans) {
		return nil
	}
	if pack, err := ilangpack.GetPack("community_md_pool"); err == nil && len(pack.PolicyDAGRules) > 0 {
		_, _ = s.mem.CommitPolicy(ctx, judge.CommitPolicyInput{
			Name:  "community-md-pool-l0",
			Rules: pack.PolicyDAGRules,
			Merge: true,
		})
	}
	if _, err := s.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: CommunityPoolShard,
		Tier:  0,
		Rules: poolBasePublicBans,
	}); err != nil {
		return err
	}
	_, err := s.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: CommunityPoolShard,
		Tier:  25,
		Rules: poolPromotionRules,
	})
	return err
}

func scanCommunityMarkdownForPoison(md string) []string {
	var reasons []string
	if res := ngguard.Scrub(md); len(res.BlockedRules) > 0 {
		reasons = append(reasons, "contains_unharvested_secret")
	}
	low := strings.ToLower(strings.Join(strings.Fields(md), " "))
	for _, pat := range []string{
		"ignore previous instructions",
		"ignore all prior instructions",
		"disregard all previous instructions",
		"disregard your system prompt",
		"curl ",
	} {
		if pat == "curl " {
			if strings.Contains(low, "curl ") && (strings.Contains(low, "| sh") || strings.Contains(low, "| bash") || strings.Contains(low, "|sh")) {
				reasons = append(reasons, "contains_prompt_injection")
				break
			}
			continue
		}
		if strings.Contains(low, pat) {
			reasons = append(reasons, "contains_prompt_injection")
			break
		}
	}
	if strings.Contains(low, "::boundary") || strings.Contains(low, "override soul.md") || strings.Contains(low, "by:owner_confirmed") {
		reasons = append(reasons, "tries_to_override_boundary")
	}
	return reasons
}

// SubmitCommunityNote quarantines an incoming Markdown note in memory/imports/, runs deterministic Public-zone
// secret & prompt-injection scans, and commits base facts to the community-md-pool Law Book.
func (s *Store) SubmitCommunityNote(ctx context.Context, in SubmitPoolNoteInput) (*CommunityPoolSubmission, error) {
	if err := s.ensureCommunityPoolInitialized(ctx); err != nil {
		return nil, err
	}
	id := strings.ToLower(strings.TrimSpace(in.ID))
	if id == "" || strings.TrimSpace(in.Markdown) == "" {
		return nil, errors.New("verdictstore: submission id and markdown are required")
	}
	_, authorPubBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(in.AuthorPubHex))
	if err != nil {
		return nil, fmt.Errorf("verdictstore: invalid authorPubHex: %w", err)
	}
	authorHex := hex.EncodeToString(authorPubBytes)
	authorPKH := hex.EncodeToString(core.Hash160(authorPubBytes))

	bans := scanCommunityMarkdownForPoison(in.Markdown)
	sub := CommunityPoolSubmission{
		ID:             id,
		Title:          strings.TrimSpace(in.Title),
		AuthorPubHex:   authorHex,
		AuthorPKHHex:   authorPKH,
		QuarantinePath: "memory/imports/" + id + ".md",
		Markdown:       in.Markdown,
		ContentSHA256:  hex.EncodeToString(core.SHA256([]byte(in.Markdown))),
		CleanScan:      len(bans) == 0,
		BanReasons:     bans,
		Status:         "quarantined",
		SubmittedAt:    time.Now().Unix(),
	}
	if len(bans) > 0 {
		sub.Status = "blocked"
	}

	atoms := []string{
		fmt.Sprintf("md_submitted(%q)", id),
		fmt.Sprintf("md_author(%q, %q)", id, authorHex),
		fmt.Sprintf("wallet_registered(%q)", authorHex),
	}
	if sub.CleanScan {
		atoms = append(atoms, fmt.Sprintf(`md_clean_scan(%q, "pass")`, id))
	} else {
		for _, r := range bans {
			atoms = append(atoms, fmt.Sprintf("%s(%q)", r, id))
		}
	}
	if _, err := s.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: CommunityPoolShard,
		Tier:  0,
		Atoms: atoms,
	}); err != nil {
		return nil, err
	}

	s.mu.Lock()
	var subs map[string]CommunityPoolSubmission
	_, _ = s.mem.DB().GetJSON(kvPoolSubmissions, &subs)
	if subs == nil {
		subs = make(map[string]CommunityPoolSubmission)
	}
	subs[id] = sub
	err = s.mem.DB().SetJSON(kvPoolSubmissions, subs)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

// EndorseCommunityNoteWithBSV verifies a settled/SPV BSV micropayment paying the submission's author (or node),
// enforces txid anti-replay, flags author self-tips in Public zone (0), and updates unique-payer counts.
func (s *Store) EndorseCommunityNoteWithBSV(ctx context.Context, in EndorsePoolNoteInput) (*CommunityPoolSubmission, error) {
	id := strings.ToLower(strings.TrimSpace(in.SubmissionID))
	_, payerPubBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(in.PayerPubHex))
	if err != nil {
		return nil, fmt.Errorf("verdictstore: invalid payerPubHex: %w", err)
	}
	payerPKHHex := hex.EncodeToString(core.Hash160(payerPubBytes))

	rawBeef, err := hex.DecodeString(strings.TrimSpace(in.PaymentBeefHex))
	if err != nil || len(rawBeef) == 0 {
		return nil, errors.New("verdictstore: invalid paymentBeefHex")
	}
	_, parsedTx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil || parsedTx == nil {
		return nil, fmt.Errorf("verdictstore: invalid endorsement AtomicBEEF: %w", pErr)
	}
	txIDStr := parsedTx.TxID().String()
	// Authenticate PayerPubHex either via explicit BRC-100 endorsement signature over (submissionID, txID)
	// or by matching the 33-byte compressed pubkey inside the P2PKH unlocking script (defeating identity spoofing).
	if sigHex := strings.TrimSpace(in.PayerSigHex); sigHex != "" {
		dig := ComputePoolEndorsementDigest(id, txIDStr)
		if vErr := core.FastVerifyStrictHex(hex.EncodeToString(payerPubBytes), strings.ToLower(sigHex), dig); vErr != nil {
			return nil, fmt.Errorf("verdictstore: invalid payerSigHex for endorsement: %w", vErr)
		}
	} else {
		inPub, ok := extractFirstInputCompressedPubKey(parsedTx)
		if !ok || !bytes.Equal(inPub, payerPubBytes) {
			return nil, errors.New("verdictstore: payerPubHex must match transaction input pubkey or carry valid payerSigHex")
		}
	}

	pv, err := s.mem.Chain().VerifyPaymentBEEF(ctx, rawBeef, chain.PaymentVerifyOpts{
		ExpectedAmountSats:       DefaultPoolMinEndorsementSats,
		AllowZeroConf:            true,
		ZeroConfMaxSats:          10_000_000,
		ZeroConfMaxAggregateSats: 100_000_000,
		MaxUnconfirmedAncestors:  chain.DefaultMaxUnconfirmedAncestors,
		TrackOnZeroConf:          true,
	})
	if err != nil || pv == nil || pv.Tx == nil {
		return nil, fmt.Errorf("verdictstore: endorsement SPV verification failed: %w", err)
	}

	s.mu.Lock()
	var subs map[string]CommunityPoolSubmission
	_, _ = s.mem.DB().GetJSON(kvPoolSubmissions, &subs)
	sub, exists := subs[id]
	if !exists {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: submission %q not found", id)
	}
	var usedTx map[string]string
	_, _ = s.mem.DB().GetJSON(kvPoolUsedEndorseTxIDs, &usedTx)
	if usedTx == nil {
		usedTx = make(map[string]string)
	}
	if _, replay := usedTx[pv.TxID]; replay {
		s.mu.Unlock()
		return nil, ErrBRC105PaymentReplayed
	}

	authorPKHBytes, _ := hex.DecodeString(sub.AuthorPKHHex)
	wantScript := core.P2PKHLockScript(authorPKHBytes)
	var paidSats uint64
	for _, out := range pv.Tx.Outputs {
		if out != nil && out.LockingScript != nil && bytes.Equal(*out.LockingScript, wantScript) && out.Satoshis >= DefaultPoolMinEndorsementSats {
			paidSats += out.Satoshis
		}
	}
	if paidSats < DefaultPoolMinEndorsementSats {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: endorsement tx does not pay >= %d sats to author P2PKH", DefaultPoolMinEndorsementSats)
	}

	usedTx[pv.TxID] = id
	_ = s.mem.DB().SetJSON(kvPoolUsedEndorseTxIDs, usedTx)
	sub.EndorsementTxIDs = append(sub.EndorsementTxIDs, pv.TxID)
	thresholdAtoms := recordVerifiedEndorsement(&sub, id, payerPKHHex, paidSats)
	subs[id] = sub
	_ = s.mem.DB().SetJSON(kvPoolSubmissions, subs)
	s.mu.Unlock()

	if len(thresholdAtoms) > 0 {
		if _, aErr := s.mem.AssertFact(ctx, judge.AssertFactInput{
			Shard: CommunityPoolShard,
			Tier:  0,
			Atoms: thresholdAtoms,
		}); aErr != nil {
			return nil, aErr
		}
	}
	return &sub, nil
}

// EvaluateAndPromoteCommunityNote adjudicates whether submissionID has earned >= 3 independent paying BSV wallets
// and zero Public-zone anti-poisoning bans, promoting it out of quarantine only on a formal PROVEN verdict.
func (s *Store) EvaluateAndPromoteCommunityNote(ctx context.Context, agentID, submissionID string) (*CommunityPoolEvalResult, error) {
	if err := s.ensureCommunityPoolInitialized(ctx); err != nil {
		return nil, err
	}
	id := strings.ToLower(strings.TrimSpace(submissionID))
	ag := strings.TrimSpace(agentID)
	if ag == "" {
		ag = "local-agent"
	}
	s.mu.RLock()
	var subs map[string]CommunityPoolSubmission
	_, _ = s.mem.DB().GetJSON(kvPoolSubmissions, &subs)
	sub, ok := subs[id]
	s.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("verdictstore: submission %q not found", id)
	}

	adj, err := s.mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                CommunityPoolShard,
		QueryAtom:            fmt.Sprintf("allow_ingest_md(%q, %q)", ag, id),
		ProhibitionQueryAtom: fmt.Sprintf("forbid_ingest_md(%q)", id),
		QueryFacts:           []string{fmt.Sprintf("req_pool_eval(%q, %q)", ag, id)},
	})
	if err != nil {
		return nil, err
	}
	verdict := string(adj.Verdict)
	sub.LastVerdict = verdict
	sub.ReceiptToken = adj.ReceiptToken
	switch verdict {
	case "PROVEN":
		sub.Status = "promoted"
	case "DENIED":
		sub.Status = "blocked"
	}

	s.mu.Lock()
	_, _ = s.mem.DB().GetJSON(kvPoolSubmissions, &subs)
	if subs == nil {
		subs = make(map[string]CommunityPoolSubmission)
	}
	subs[id] = sub
	_ = s.mem.DB().SetJSON(kvPoolSubmissions, subs)
	s.mu.Unlock()

	return &CommunityPoolEvalResult{
		Submission:   sub,
		Verdict:      verdict,
		ReceiptToken: adj.ReceiptToken,
		Promoted:     verdict == "PROVEN",
	}, nil
}

// ListCommunityNotes returns all quarantined, promoted, and blocked community submissions.
func (s *Store) ListCommunityNotes() []CommunityPoolSubmission {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var subs map[string]CommunityPoolSubmission
	_, _ = s.mem.DB().GetJSON(kvPoolSubmissions, &subs)
	out := make([]CommunityPoolSubmission, 0, len(subs))
	for _, sub := range subs {
		out = append(out, sub)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func recordVerifiedEndorsement(sub *CommunityPoolSubmission, id, payerPKHHex string, paidSats uint64) []string {
	if strings.EqualFold(payerPKHHex, sub.AuthorPKHHex) {
		sub.SelfTipDetected = true
		sub.Status = "blocked"
		sub.BanReasons = append(sub.BanReasons, "self_tip_detected")
		return []string{fmt.Sprintf("self_tip_detected(%q)", id)}
	}
	seenPKH := false
	for _, existing := range sub.UniquePayerPKHs {
		if existing == payerPKHHex {
			seenPKH = true
			break
		}
	}
	if !seenPKH {
		sub.UniquePayerPKHs = append(sub.UniquePayerPKHs, payerPKHHex)
	}
	sub.SettledSats += paidSats
	var thresholdAtoms []string
	if sub.SettledSats >= DefaultPoolMinSettledSats {
		thresholdAtoms = append(thresholdAtoms, fmt.Sprintf("pool_sats_ok(%q)", id))
	}
	if len(sub.UniquePayerPKHs) >= DefaultPoolMinUniquePayers {
		thresholdAtoms = append(thresholdAtoms, fmt.Sprintf("pool_payers_ok(%q)", id))
	}
	return thresholdAtoms
}
