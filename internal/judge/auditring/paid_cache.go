package auditring

import (
	"context"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	kvPaidReceiptIndex    = "lawbook:buyer_paid_receipt_index:v1"
	KVPaidReceiptPrefix   = "lawbook:buyer_paid_receipt:v1:"
	kvPaidReceiptPrefix   = KVPaidReceiptPrefix
	maxCachedPaidReceipts = 256
)

type PaidReceiptKV interface {
	SetJSON(key string, v any) error
	GetJSON(key string, dst any) (bool, error)
	DeleteKV(key string) error
}

func SavePaidReceipt(db PaidReceiptKV, entry CachedPaidReceipt) {
	if db == nil || entry.Bundle == nil {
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
	if err := db.SetJSON(kvPaidReceiptPrefix+h, entry); err != nil {
		return
	}
	var idx []string
	_, _ = db.GetJSON(kvPaidReceiptIndex, &idx)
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
		_ = db.DeleteKV(kvPaidReceiptPrefix + evict)
	}
	_ = db.SetJSON(kvPaidReceiptIndex, next)
}

func LoadPaidReceipt(db PaidReceiptKV, tokenOrHash string) (*CachedPaidReceipt, string, string, bool) {
	if db == nil {
		return nil, "", "", false
	}
	h, err := reasoning.ParseReceiptToken(tokenOrHash)
	if err != nil {
		return nil, "", "", false
	}
	tok, _ := reasoning.ReceiptToken(h)
	var entry CachedPaidReceipt
	ok, err := db.GetJSON(kvPaidReceiptPrefix+h, &entry)
	if err != nil || !ok || entry.Bundle == nil {
		return nil, h, tok, false
	}
	return &entry, h, tok, true
}

type VerifyPaidReceiptInput struct {
	DB               PaidReceiptKV
	TokenOrHash      string
	MaxBlockHeight   int64
	Principal        policy.Principal
	IsOperator       bool
	CheckpointFn     func(string) (uint64, map[uint64]string)
	FailDetailFn     func(*verifycore.AuditBundleVerification, error) string
}

func VerifyPaidReceipt(ctx context.Context, in VerifyPaidReceiptInput) (*memengine.ReceiptVerification, bool) {
	entry, h, tok, ok := LoadPaidReceipt(in.DB, in.TokenOrHash)
	if !ok {
		return nil, false
	}
	if !in.IsOperator && int64(entry.Bundle.DerivedTier) > in.Principal.Level {
		return &memengine.ReceiptVerification{
			OK: false, Verdict: "red", Reason: "insufficient clearance to verify classified receipt",
			ReceiptHash: h, ReceiptToken: tok, TruthNote: reasoning.TruthNote,
		}, true
	}
	var headSeq uint64
	var logRoots map[uint64]string
	if in.CheckpointFn != nil {
		headSeq, logRoots = in.CheckpointFn(entry.ProviderPubHex)
	}
	vRes, failReason := ValidateCachedPaidReceiptBundle(ctx, entry, h, headSeq, logRoots, in.FailDetailFn)
	if failReason != "" {
		return &memengine.ReceiptVerification{
			OK: false, Verdict: "red", Reason: failReason,
			ReceiptHash: h, ReceiptToken: tok, TruthNote: reasoning.TruthNote,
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
	return &memengine.ReceiptVerification{
		OK: true, Verdict: verdict, Finality: vRes.Finality, Reason: reason,
		ReceiptHash: h, ReceiptToken: tok, Receipt: &rcpCopy,
		ReceiptAnchored: vRes.Finality == "block_settled", ReceiptBroadcast: vRes.Finality == "mempool_accepted",
		PolicyAnchored: vRes.PolicyDAGVerified > 0, OntologyAnchored: vRes.TierRulesProofsVerified > 0 || vRes.RulesVerified > 0,
		DerivationsVerified: vRes.DerivationsVerified, CitationsChecked: vRes.CitationsVerified,
		CitationsMined: vRes.CitationsMined, CitationsBroadcast: vRes.CitationsBroadcast,
		HistoricalMaxHeight: in.MaxBlockHeight, TruthNote: reasoning.TruthNote,
	}, true
}
