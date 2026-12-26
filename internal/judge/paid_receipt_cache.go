package judge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	kvPaidReceiptIndex    = "lawbook:buyer_paid_receipt_index:v1"
	kvPaidReceiptPrefix   = "lawbook:buyer_paid_receipt:v1:"
	maxCachedPaidReceipts = 256
)

// CachedPaidReceipt stores a verified AuditBundle received by a Buyer from an external pay-per-use
// Hub offer so the Buyer can later re-verify its own nektarr1.* receipt token locally (via
// GET /v1/verify/{token}, /verify#nektarr1.<token>, MCP verify, or ExportAuditBundle) while the
// Provider preserves strict ZeroRetention.
type CachedPaidReceipt struct {
	ReceiptHash        string                  `json:"receiptHash"`
	ReceiptToken       string                  `json:"receiptToken"`
	OfferID            string                  `json:"offerId,omitempty"`
	HubURL             string                  `json:"hubUrl,omitempty"`
	ProviderPubHex     string                  `json:"providerPubHex"`
	ExpectedRulesRoot  string                  `json:"expectedRulesRoot,omitempty"`
	ExpectedPolicyRoot string                  `json:"expectedPolicyRoot,omitempty"`
	ExpectedABoxMode   string                  `json:"expectedAboxMode,omitempty"`
	ExpectedABoxRoot   string                  `json:"expectedAboxRoot,omitempty"`
	PaidSats           uint64                  `json:"paidSats,omitempty"`
	PaidTxID           string                  `json:"paidTxId,omitempty"`
	CachedAt           int64                   `json:"cachedAt"`
	Bundle             *verifycore.AuditBundle `json:"bundle"`
}

// cacheVerifiedPaidReceipt persists a cryptographically verified paid AuditBundle in the Buyer's
// local SQLite KV store with bounded FIFO/LRU eviction. Must ONLY be called after VerifyAuditBundle
// and Hub manifest root checks have succeeded.
func (s *Service) cacheVerifiedPaidReceipt(entry CachedPaidReceipt) {
	if s == nil || s.db == nil || entry.Bundle == nil {
		return
	}
	h := strings.ToLower(strings.TrimSpace(entry.ReceiptHash))
	if h == "" && strings.TrimSpace(entry.ReceiptToken) != "" {
		if parsed, err := reasoning.ParseReceiptToken(entry.ReceiptToken); err == nil {
			h = parsed
		}
	}
	if h == "" {
		if computed, err := reasoning.ReceiptHash(entry.Bundle.Receipt); err == nil {
			h = computed
		}
	}
	if h == "" {
		return
	}
	tok := strings.TrimSpace(entry.ReceiptToken)
	if tok == "" {
		tok, _ = reasoning.ReceiptToken(h)
	}
	entry.ReceiptHash = h
	entry.ReceiptToken = tok
	if entry.CachedAt <= 0 {
		entry.CachedAt = time.Now().Unix()
	}

	s.paidCacheMu.Lock()
	defer s.paidCacheMu.Unlock()

	if err := s.db.SetJSON(kvPaidReceiptPrefix+h, entry); err != nil {
		return
	}
	var idx []string
	_, _ = s.db.GetJSON(kvPaidReceiptIndex, &idx)
	next := make([]string, 0, len(idx)+1)
	for _, existing := range idx {
		if existing != "" && existing != h {
			next = append(next, existing)
		}
	}
	next = append(next, h)
	for len(next) > maxCachedPaidReceipts {
		evict := next[0]
		next = next[1:]
		_ = s.db.DeleteKV(kvPaidReceiptPrefix + evict)
	}
	_ = s.db.SetJSON(kvPaidReceiptIndex, next)
}

func (s *Service) loadCachedPaidReceipt(tokenOrHash string) (*CachedPaidReceipt, string, string, bool) {
	if s == nil || s.db == nil {
		return nil, "", "", false
	}
	h, err := reasoning.ParseReceiptToken(tokenOrHash)
	if err != nil {
		return nil, "", "", false
	}
	tok, _ := reasoning.ReceiptToken(h)
	var entry CachedPaidReceipt
	ok, err := s.db.GetJSON(kvPaidReceiptPrefix+h, &entry)
	if err != nil || !ok || entry.Bundle == nil {
		return nil, h, tok, false
	}
	return &entry, h, tok, true
}

func validateCachedPaidReceiptBundle(
	ctx context.Context,
	entry *CachedPaidReceipt,
	expectedHash string,
) (*verifycore.AuditBundleVerification, string) {
	return validateCachedPaidReceiptBundleWithCheckpoints(ctx, entry, expectedHash, 0, nil)
}

func validateCachedPaidReceiptBundleWithCheckpoints(
	ctx context.Context,
	entry *CachedPaidReceipt,
	expectedHash string,
	knownHeadSeq uint64,
	knownLogRoots map[uint64]string,
) (*verifycore.AuditBundleVerification, string) {
	if entry == nil || entry.Bundle == nil {
		return nil, "cached paid receipt bundle is missing"
	}
	recomputed, err := reasoning.ReceiptHash(entry.Bundle.Receipt)
	if err != nil || !strings.EqualFold(recomputed, expectedHash) {
		return nil, "cached paid receipt hash mismatch"
	}
	vRes, vErr := verifycore.VerifyAuditBundle(ctx, entry.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:    true,
		AllowUnanchored:      true,
		TrustedPolicyDAGRoot: entry.ExpectedPolicyRoot,
		ExpectedGenesisPub:   entry.ProviderPubHex,
		KnownIssuerHeadSeq:   knownHeadSeq,
		KnownIssuerLogRoots:  knownLogRoots,
	})
	if vErr != nil || vRes == nil || !vRes.OK {
		return vRes, fmt.Sprintf("cached paid AuditBundle failed offline verification: %s", auditVerifyFailureDetail(vRes, vErr))
	}
	tr := entry.Bundle.Adjudication
	if entry.ExpectedRulesRoot != "" && (tr == nil || !strings.EqualFold(tr.RulesRoot, entry.ExpectedRulesRoot)) {
		return vRes, "cached paid receipt rulesRoot mismatch"
	}
	if entry.ExpectedABoxMode == "pinned" && entry.ExpectedABoxRoot != "" && (tr == nil || !strings.EqualFold(tr.ABoxRoot, entry.ExpectedABoxRoot)) {
		return vRes, "cached paid receipt pinned aboxRoot mismatch"
	}
	if entry.ExpectedABoxMode == "anchored_tip" && entry.ProviderPubHex != "" && tr != nil && tr.SignerPub != "" && !strings.EqualFold(tr.SignerPub, entry.ProviderPubHex) {
		return vRes, "cached paid receipt transition signerPub mismatch"
	}
	return vRes, ""
}

func (s *Service) verifyCachedPaidReceipt(
	ctx context.Context,
	tokenOrHash string,
	maxBlockHeight int64,
	principal policy.Principal,
) (*ReceiptVerification, bool) {
	entry, h, tok, ok := s.loadCachedPaidReceipt(tokenOrHash)
	if !ok {
		return nil, false
	}
	if !isOperatorPrincipal(principal) && int64(entry.Bundle.DerivedTier) > principal.Level {
		return &ReceiptVerification{
			OK:           false,
			Verdict:      "red",
			Reason:       "insufficient clearance to verify classified receipt",
			ReceiptHash:  h,
			ReceiptToken: tok,
			TruthNote:    reasoning.TruthNote,
		}, true
	}
	headSeq, logRoots := s.GetIssuerCheckpoint(entry.ProviderPubHex)
	vRes, failReason := validateCachedPaidReceiptBundleWithCheckpoints(ctx, entry, h, headSeq, logRoots)
	if failReason != "" {
		return &ReceiptVerification{
			OK:           false,
			Verdict:      "red",
			Reason:       failReason,
			ReceiptHash:  h,
			ReceiptToken: tok,
			TruthNote:    reasoning.TruthNote,
		}, true
	}
	rcpCopy := entry.Bundle.Receipt
	verdict := vRes.Verdict
	if verdict == "" {
		verdict = "amber"
	}
	reason := strings.TrimSpace(vRes.Reason)
	if reason == "" {
		reason = "verified from local buyer paid-verdict cache (offline AuditBundle + RulesRoot matched)"
	}
	return &ReceiptVerification{
		OK:                  true,
		Verdict:             verdict,
		Finality:            vRes.Finality,
		Reason:              reason,
		ReceiptHash:         h,
		ReceiptToken:        tok,
		Receipt:             &rcpCopy,
		ReceiptAnchored:     vRes.Finality == "block_settled",
		ReceiptBroadcast:    vRes.Finality == "mempool_accepted",
		PolicyAnchored:      vRes.PolicyDAGVerified > 0,
		OntologyAnchored:    vRes.TierRulesProofsVerified > 0 || vRes.RulesVerified > 0,
		DerivationsVerified: vRes.DerivationsVerified,
		CitationsChecked:    vRes.CitationsVerified,
		CitationsMined:      vRes.CitationsMined,
		CitationsBroadcast:  vRes.CitationsBroadcast,
		HistoricalMaxHeight: maxBlockHeight,
		TruthNote:           reasoning.TruthNote,
	}, true
}

func (s *Service) loadVerifiedPaidReceiptBundle(ctx context.Context, tokenOrHash string) (*verifycore.AuditBundle, bool) {
	entry, h, _, ok := s.loadCachedPaidReceipt(tokenOrHash)
	if !ok {
		return nil, false
	}
	headSeq, logRoots := s.GetIssuerCheckpoint(entry.ProviderPubHex)
	if _, failReason := validateCachedPaidReceiptBundleWithCheckpoints(ctx, entry, h, headSeq, logRoots); failReason != "" {
		return nil, false
	}
	return entry.Bundle, true
}

// VerifyReceipt validates a nektarr1.* token or 64-hex hash, checking both locally committed
// receipts and any locally cached, cryptographically verified paid AuditBundles received as a Buyer.
func (s *Service) VerifyReceipt(ctx context.Context, tokenOrHash string) (*ReceiptVerification, error) {
	return s.VerifyReceiptAtHeight(ctx, tokenOrHash, 0)
}

// VerifyReceiptAtHeight validates a nektarr1.* token or 64-hex hash at an optional historical height.
func (s *Service) VerifyReceiptAtHeight(ctx context.Context, tokenOrHash string, maxBlockHeight int64) (*ReceiptVerification, error) {
	return s.VerifyReceiptAuthorized(ctx, tokenOrHash, maxBlockHeight, ownerPrincipal())
}

// VerifyReceiptAuthorized validates a nektarr1.* token or 64-hex hash while enforcing principal
// clearance, falling back to Buyer's locally cached & fail-closed re-verified paid AuditBundles
// when the receipt is not present in the local ReceiptsShard.
func (s *Service) VerifyReceiptAuthorized(
	ctx context.Context,
	tokenOrHash string,
	maxBlockHeight int64,
	principal policy.Principal,
) (*ReceiptVerification, error) {
	if principal.ID == "" {
		principal = policy.Principal{Type: "Agent", ID: "verifier", Level: 0}
	}
	ver, err := s.Service.VerifyReceiptAuthorized(ctx, tokenOrHash, maxBlockHeight, principal)
	if err != nil || ver == nil || ver.OK || ver.Reason != "receipt not found" {
		return ver, err
	}
	if cachedVer, ok := s.verifyCachedPaidReceipt(ctx, tokenOrHash, maxBlockHeight, principal); ok {
		return cachedVer, nil
	}
	return ver, nil
}
