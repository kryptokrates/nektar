package auditring

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	flushInterval = 100 * time.Millisecond
	maxPending    = 4096
)

type Event struct {
	Shard         string
	Principal     policy.Principal
	Allowed       bool
	ChainAgentKey string
	ChainObs      any
}

// Ring coalesces read-only fast-gate `__access__` audit events into 100ms background batches
// so synchronous PreToolUse read checks run in <1ms with zero synchronous SQLite WAL fsyncs
// while draining deterministically on Service.Close().
type Ring struct {
	flushFn func(context.Context, []Event)
	mu      sync.Mutex
	pending []Event
	wakeCh  chan struct{}
	stopCh  chan struct{}
	doneCh  chan struct{}
	closed  bool
}

func New(flushFn func(context.Context, []Event)) *Ring {
	r := &Ring{
		flushFn: flushFn,
		wakeCh:  make(chan struct{}, 1),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	go r.loop()
	return r
}

func (r *Ring) Enqueue(ev Event) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		if r.flushFn != nil {
			r.flushFn(context.Background(), []Event{ev})
		}
		return
	}
	if len(r.pending) < maxPending {
		r.pending = append(r.pending, ev)
	}
	shouldWake := len(r.pending) >= 64
	r.mu.Unlock()
	if shouldWake {
		select {
		case r.wakeCh <- struct{}{}:
		default:
		}
	}
}

func (r *Ring) loop() {
	defer close(r.doneCh)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopCh:
			r.flushBatch()
			return
		case <-r.wakeCh:
			r.flushBatch()
		case <-ticker.C:
			r.flushBatch()
		}
	}
}

func (r *Ring) flushBatch() {
	r.mu.Lock()
	if len(r.pending) == 0 {
		r.mu.Unlock()
		return
	}
	batch := r.pending
	r.pending = nil
	r.mu.Unlock()
	if r.flushFn != nil {
		r.flushFn(context.Background(), batch)
	}
}

func (r *Ring) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		<-r.doneCh
		return
	}
	r.closed = true
	close(r.stopCh)
	r.mu.Unlock()
	<-r.doneCh
}

// CachedPaidReceipt stores a verified AuditBundle received by a Buyer from an external pay-per-use
// Hub offer so the Buyer can later re-verify its own nektarr1.* receipt token locally while the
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

func ValidateCachedPaidReceiptBundle(
	ctx context.Context,
	entry *CachedPaidReceipt,
	expectedHash string,
	knownHeadSeq uint64,
	knownLogRoots map[uint64]string,
	failDetailFn func(*verifycore.AuditBundleVerification, error) string,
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
		detail := ""
		if failDetailFn != nil {
			detail = failDetailFn(vRes, vErr)
		}
		return vRes, fmt.Sprintf("cached paid AuditBundle failed offline verification: %s", detail)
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
