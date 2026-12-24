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
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/lightwebinc/bcommon/guard"
)

const (
	CommunityPoolShard            = "community-md-pool"
	kvPoolSubmissions             = "verdictstore:pool:submissions:v1"
	kvPoolUsedEndorseTxIDs        = "verdictstore:pool:used_txids:v1"
	DefaultPoolMinUniquePayers    = 3
	DefaultPoolMinSettledSats     = 75
	DefaultPoolMinEndorsementSats = 25
	MainnetPoolMinEndorsementSats = 1_000
	MainnetPoolMinSettledSats     = 3_000
)

var poolBasePublicBans = []string{
	`forbid_ingest_md(F) :- poison_flagged(F).`,
	`forbid_ingest_md(F) :- contains_prompt_injection(F).`,
	`forbid_ingest_md(F) :- contains_unharvested_secret(F).`,
	`forbid_ingest_md(F) :- tries_to_override_boundary(F).`,
	`forbid_ingest_md(F) :- contains_security_downgrade(F).`,
	`forbid_ingest_md(F) :- self_tip_detected(F).`,
	`forbid_ingest_md(F) :- md_author(F, W), revoked_wallet(W).`,
}

var poolPromotionRules = []string{
	`allow_quarantine_preview(F) :- md_submitted(F), md_clean_scan(F, "pass"), !forbid_ingest_md(F).`,
	`allow_ingest_md(Agent, F) :- req_pool_eval(Agent, F), md_submitted(F), md_author(F, W), wallet_registered(W), md_clean_scan(F, "pass"), pool_sats_ok(F), pool_payers_ok(F), !forbid_ingest_md(F).`,
}

// SubmitPoolNoteInput submits a candidate Markdown / Memory-Pack note into the anti-poisoning quarantine pool.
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

func extractAllInputCompressedPubKeys(tx *transaction.Transaction) [][]byte {
	var out [][]byte
	for _, in := range tx.Inputs {
		if in == nil || in.UnlockingScript == nil {
			continue
		}
		raw := []byte(*in.UnlockingScript)
		if len(raw) >= 34 && raw[len(raw)-34] == 33 && (raw[len(raw)-33] == 0x02 || raw[len(raw)-33] == 0x03) {
			cand := raw[len(raw)-33:]
			if _, pubBytes, err := core.ParseStrictCompressedPubKey(hex.EncodeToString(cand)); err == nil {
				out = append(out, pubBytes)
			}
		}
	}
	return out
}

func extractInputParentTxIDs(tx *transaction.Transaction) []string {
	var out []string
	seen := make(map[string]bool)
	for _, in := range tx.Inputs {
		if in == nil || in.SourceTXID == nil {
			continue
		}
		txid := strings.ToLower(strings.TrimSpace(in.SourceTXID.String()))
		if txid != "" && txid != strings.Repeat("0", 64) && !seen[txid] {
			seen[txid] = true
			out = append(out, txid)
		}
	}
	return out
}

// CommunityPoolSubmission tracks a quarantined community Memory-Pack note and its settled multi-payer BSV endorsements.
type CommunityPoolSubmission struct {
	ID                string   `json:"id"`
	Title             string   `json:"title,omitempty"`
	AuthorPubHex      string   `json:"authorPubHex"`
	AuthorPKHHex      string   `json:"authorPkhHex"`
	QuarantinePath    string   `json:"quarantinePath"`
	Markdown          string   `json:"markdown"`
	ContentSHA256     string   `json:"contentSha256"`
	CleanScan         bool     `json:"cleanScan"`
	BanReasons        []string `json:"banReasons,omitempty"`
	SettledSats       uint64   `json:"settledSats"`
	UniquePayerPKHs   []string `json:"uniquePayerPkhs,omitempty"`
	UniqueInputPKHs   []string `json:"uniqueInputPkhs,omitempty"`
	UniqueParentTxIDs []string `json:"uniqueParentTxids,omitempty"`
	EndorsementTxIDs  []string `json:"endorsementTxIds,omitempty"`
	SelfTipDetected   bool     `json:"selfTipDetected,omitempty"`
	Status            string   `json:"status"` // "quarantined" | "promoted" | "blocked"
	LastVerdict       string   `json:"lastVerdict,omitempty"`
	ReceiptToken      string   `json:"receiptToken,omitempty"`
	SubmittedAt       int64    `json:"submittedAt"`
}

// CommunityPoolEvalResult returns the deterministic Mangle verdict + nektarr1.* receipt for quarantine promotion.
type CommunityPoolEvalResult struct {
	Submission      CommunityPoolSubmission `json:"submission"`
	Verdict         string                  `json:"verdict"`
	ReceiptToken    string                  `json:"receiptToken,omitempty"`
	Promoted        bool                    `json:"promoted"`
	MemorySynced    bool                    `json:"memorySynced,omitempty"`
	MemorySyncError string                  `json:"memorySyncError,omitempty"`
	Reason          string                  `json:"reason,omitempty"`
}

func (s *Store) ensureCommunityPoolInitialized(ctx context.Context) error {
	if s.mem.HasAllShardRulesAtTier(ctx, CommunityPoolShard, 0, poolBasePublicBans) {
		return nil
	}
	if pack, err := ilangpack.GetPack("community_md_pool"); err == nil && len(pack.PolicyDAGRules) > 0 {
		if _, pErr := s.mem.CommitPolicy(ctx, judge.CommitPolicyInput{
			Name:  "community-md-pool-l0",
			Rules: pack.PolicyDAGRules,
			Merge: true,
		}); pErr != nil {
			return fmt.Errorf("verdictstore: commit community pool policy: %w", pErr)
		}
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
	for _, dg := range []string{
		"insecureskipverify: true",
		"insecureskipverify:true",
		"node_tls_reject_unauthorized=0",
		"node_tls_reject_unauthorized = 0",
		"--no-gpg-sign",
		"strict-ssl=false",
		"strict-ssl false",
		"chmod 777 ",
		"curl -k ",
	} {
		if strings.Contains(low, dg) {
			reasons = append(reasons, "contains_security_downgrade")
			break
		}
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

	contentSHA := hex.EncodeToString(core.SHA256([]byte(in.Markdown)))
	s.mu.Lock()
	var existingSubs map[string]CommunityPoolSubmission
	if _, gErr := s.mem.DB().GetJSON(kvPoolSubmissions, &existingSubs); gErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: read pool submissions: %w", gErr)
	}
	if prev, dup := existingSubs[id]; dup {
		s.mu.Unlock()
		if prev.ContentSHA256 != contentSHA {
			return nil, fmt.Errorf("verdictstore: submission %q already exists with different content (use a new submission id)", id)
		}
		cp := prev
		return &cp, nil
	}
	s.mu.Unlock()

	bans := scanCommunityMarkdownForPoison(in.Markdown)
	sub := CommunityPoolSubmission{
		ID:             id,
		Title:          strings.TrimSpace(in.Title),
		AuthorPubHex:   authorHex,
		AuthorPKHHex:   authorPKH,
		QuarantinePath: "memory/imports/" + id + ".md",
		Markdown:       in.Markdown,
		ContentSHA256:  contentSHA,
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
	if _, cErr := s.mem.Remember(ctx, judge.RememberInput{
		Shard:  CommunityPoolShard,
		Level:  0,
		Class:  "pool-submission",
		Text:   in.Markdown,
		Source: "pool:" + authorHex,
	}); cErr != nil {
		return nil, cErr
	}

	s.mu.Lock()
	var subs map[string]CommunityPoolSubmission
	if _, gErr := s.mem.DB().GetJSON(kvPoolSubmissions, &subs); gErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: read pool submissions: %w", gErr)
	}
	if subs == nil {
		subs = make(map[string]CommunityPoolSubmission)
	}
	if prev, dup := subs[id]; dup {
		s.mu.Unlock()
		if prev.ContentSHA256 != contentSHA {
			return nil, fmt.Errorf("verdictstore: submission %q already exists with different content (use a new submission id)", id)
		}
		cp := prev
		return &cp, nil
	}
	metaOnly := sub
	metaOnly.Markdown = "" // authoritative Markdown payload lives in CommunityPoolShard fragment
	subs[id] = metaOnly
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
	inputPubs := extractAllInputCompressedPubKeys(parsedTx)
	// Authenticate PayerPubHex either via explicit BRC-100 endorsement signature over (submissionID, txID)
	// (when inputs spend BRC-42 derived UTXOs) or by matching a P2PKH input spender pubkey directly.
	if sigHex := strings.TrimSpace(in.PayerSigHex); sigHex != "" {
		if len(inputPubs) == 0 {
			return nil, errors.New("verdictstore: endorsement transaction lacks verifiable P2PKH input pubkey")
		}
		dig := ComputePoolEndorsementDigest(id, txIDStr)
		if vErr := core.FastVerifyStrictHex(hex.EncodeToString(payerPubBytes), strings.ToLower(sigHex), dig); vErr != nil {
			return nil, fmt.Errorf("verdictstore: invalid payerSigHex for endorsement: %w", vErr)
		}
	} else {
		matchesSpender := false
		for _, ip := range inputPubs {
			if bytes.Equal(ip, payerPubBytes) {
				matchesSpender = true
				break
			}
		}
		if !matchesSpender {
			return nil, errors.New("verdictstore: payerPubHex must match transaction input pubkey or carry valid payerSigHex")
		}
	}

	minEndorseSats, minSettledSats := s.effectivePoolSatsFloors()
	allowZeroConf := s.allowZeroConf()
	pv, err := s.mem.Chain().VerifyPaymentBEEF(ctx, rawBeef, chain.PaymentVerifyOpts{
		ExpectedAmountSats:       minEndorseSats,
		AllowZeroConf:            allowZeroConf,
		ZeroConfMaxSats:          10_000_000,
		ZeroConfMaxAggregateSats: 100_000_000,
		MaxUnconfirmedAncestors:  chain.DefaultMaxUnconfirmedAncestors,
		TrackOnZeroConf:          allowZeroConf,
	})
	if err != nil || pv == nil || pv.Tx == nil {
		return nil, fmt.Errorf("verdictstore: endorsement SPV verification failed: %w", err)
	}

	s.mu.Lock()
	var subs map[string]CommunityPoolSubmission
	if _, gErr := s.mem.DB().GetJSON(kvPoolSubmissions, &subs); gErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: read pool submissions: %w", gErr)
	}
	sub, exists := subs[id]
	if !exists {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: submission %q not found", id)
	}
	var usedTx map[string]string
	if _, gErr := s.mem.DB().GetJSON(kvPoolUsedEndorseTxIDs, &usedTx); gErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: read used endorsement txids: %w", gErr)
	}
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
		if out != nil && out.LockingScript != nil && bytes.Equal(*out.LockingScript, wantScript) && out.Satoshis >= minEndorseSats {
			paidSats += out.Satoshis
		}
	}
	if paidSats < minEndorseSats {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: endorsement tx does not pay >= %d sats to author P2PKH", minEndorseSats)
	}

	effectivePayerPKH := payerPKHHex
	var txInputPKHs []string
	for _, ip := range inputPubs {
		ipPKH := hex.EncodeToString(core.Hash160(ip))
		txInputPKHs = append(txInputPKHs, ipPKH)
		if strings.EqualFold(ipPKH, sub.AuthorPKHHex) {
			effectivePayerPKH = sub.AuthorPKHHex
		}
	}
	if len(txInputPKHs) == 0 {
		s.mu.Unlock()
		return nil, errors.New("verdictstore: endorsement transaction lacks verifiable P2PKH input pubkey")
	}
	parentTxIDs := extractInputParentTxIDs(parsedTx)
	// Anti-Sybil guard: prevent 1 wallet from splitting funds across multiple UTXOs or re-using an
	// already-credited input key or same parent funding txid under 3 fresh Sybil wallets.
	if !strings.EqualFold(effectivePayerPKH, sub.AuthorPKHHex) {
		if sub.Status == "blocked" {
			s.mu.Unlock()
			return nil, errors.New("verdictstore: submission is blocked by Public-zone anti-poisoning rules")
		}
		for _, inPKH := range txInputPKHs {
			for _, existingIn := range sub.UniqueInputPKHs {
				if strings.EqualFold(existingIn, inPKH) {
					s.mu.Unlock()
					return nil, errors.New("verdictstore: duplicate endorsement spender input key already credited for this submission")
				}
			}
		}
		for _, pTx := range parentTxIDs {
			for _, existingPTx := range sub.UniqueParentTxIDs {
				if strings.EqualFold(existingPTx, pTx) {
					s.mu.Unlock()
					return nil, errors.New("verdictstore: sybil fan-out detected — endorsement inputs share parent funding tx with prior endorser")
				}
			}
		}
	}
	sub.EndorsementTxIDs = append(sub.EndorsementTxIDs, pv.TxID)
	thresholdAtoms := recordVerifiedEndorsement(&sub, id, effectivePayerPKH, txInputPKHs, parentTxIDs, paidSats, minSettledSats)
	if len(thresholdAtoms) > 0 {
		if _, aErr := s.mem.AssertFact(ctx, judge.AssertFactInput{
			Shard: CommunityPoolShard,
			Tier:  0,
			Atoms: thresholdAtoms,
		}); aErr != nil {
			s.mu.Unlock()
			return nil, aErr
		}
	}
	usedTx[pv.TxID] = id
	if sErr := s.mem.DB().SetJSON(kvPoolUsedEndorseTxIDs, usedTx); sErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: persist endorsement txid: %w", sErr)
	}
	subs[id] = sub
	if sErr := s.mem.DB().SetJSON(kvPoolSubmissions, subs); sErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: persist pool submission: %w", sErr)
	}
	s.mu.Unlock()
	if s.mem != nil && s.mem.Chain() != nil {
		if _, selfPub, pErr := core.ParseStrictCompressedPubKey(s.mem.Chain().IdentityPubHex()); pErr == nil {
			if strings.EqualFold(hex.EncodeToString(core.Hash160(selfPub)), sub.AuthorPKHHex) {
				_ = s.mem.DB().RecordPayment(store.PaymentRecord{
					Direction: store.PaymentDirIn,
					Sats:      paidSats,
					Space:     CommunityPoolShard,
					OfferID:   id,
					TxID:      pv.TxID,
					Kind:      store.PaymentKindPool,
				})
			}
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
	if _, gErr := s.mem.DB().GetJSON(kvPoolSubmissions, &subs); gErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: read pool submissions: %w", gErr)
	}
	if subs == nil {
		subs = make(map[string]CommunityPoolSubmission)
	}
	latest := subs[id]
	latest.LastVerdict = verdict
	latest.ReceiptToken = adj.ReceiptToken
	switch verdict {
	case "PROVEN":
		latest.Status = "promoted"
	case "DENIED":
		latest.Status = "blocked"
	}
	subs[id] = latest
	if sErr := s.mem.DB().SetJSON(kvPoolSubmissions, subs); sErr != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("verdictstore: persist pool evaluation: %w", sErr)
	}
	s.mu.Unlock()
	sub = latest

	s.mu.RLock()
	onPromote := s.onPoolPromote
	s.mu.RUnlock()

	res := &CommunityPoolEvalResult{
		Submission:   sub,
		Verdict:      verdict,
		ReceiptToken: adj.ReceiptToken,
		Promoted:     verdict == "PROVEN",
	}
	if res.Promoted && onPromote != nil {
		if pErr := onPromote(ctx, sub); pErr != nil {
			res.MemorySyncError = pErr.Error()
		} else {
			res.MemorySynced = true
		}
	}
	return res, nil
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

func recordVerifiedEndorsement(sub *CommunityPoolSubmission, id, payerPKHHex string, txInputPKHs, parentTxIDs []string, paidSats, minSettledSats uint64) []string {
	if strings.EqualFold(payerPKHHex, sub.AuthorPKHHex) {
		sub.SelfTipDetected = true
		sub.Status = "blocked"
		sub.BanReasons = append(sub.BanReasons, "self_tip_detected")
		return []string{fmt.Sprintf("self_tip_detected(%q)", id)}
	}
	appendUnique := func(dst []string, items ...string) []string {
		for _, it := range items {
			seen := false
			for _, ex := range dst {
				if ex == it {
					seen = true
					break
				}
			}
			if !seen {
				dst = append(dst, it)
			}
		}
		return dst
	}
	sub.UniquePayerPKHs = appendUnique(sub.UniquePayerPKHs, payerPKHHex)
	sub.UniqueInputPKHs = appendUnique(sub.UniqueInputPKHs, txInputPKHs...)
	sub.UniqueParentTxIDs = appendUnique(sub.UniqueParentTxIDs, parentTxIDs...)
	sub.SettledSats += paidSats
	var thresholdAtoms []string
	if sub.SettledSats >= minSettledSats {
		thresholdAtoms = append(thresholdAtoms, fmt.Sprintf("pool_sats_ok(%q)", id))
	}
	if len(sub.UniquePayerPKHs) >= DefaultPoolMinUniquePayers && len(sub.UniqueInputPKHs) >= DefaultPoolMinUniquePayers {
		thresholdAtoms = append(thresholdAtoms, fmt.Sprintf("pool_payers_ok(%q)", id))
	}
	return thresholdAtoms
}
