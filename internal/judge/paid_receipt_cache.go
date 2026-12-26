package judge

import (
	"context"

	"github.com/kryptokrates/nektar/internal/judge/auditring"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const kvPaidReceiptPrefix = auditring.KVPaidReceiptPrefix

type CachedPaidReceipt = auditring.CachedPaidReceipt

func (s *Service) cacheVerifiedPaidReceipt(entry CachedPaidReceipt) {
	if s == nil || s.db == nil || entry.Bundle == nil {
		return
	}
	s.paidCacheMu.Lock()
	defer s.paidCacheMu.Unlock()
	auditring.SavePaidReceipt(s.db, entry)
}

func (s *Service) loadVerifiedPaidReceiptBundle(ctx context.Context, tokenOrHash string) (*verifycore.AuditBundle, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	entry, h, _, ok := auditring.LoadPaidReceipt(s.db, tokenOrHash)
	if !ok {
		return nil, false
	}
	headSeq, logRoots := s.GetIssuerCheckpoint(entry.ProviderPubHex)
	if _, failReason := auditring.ValidateCachedPaidReceiptBundle(ctx, entry, h, headSeq, logRoots, auditVerifyFailureDetail); failReason != "" {
		return nil, false
	}
	return entry.Bundle, true
}

func (s *Service) VerifyReceipt(ctx context.Context, tokenOrHash string) (*ReceiptVerification, error) {
	return s.VerifyReceiptAtHeight(ctx, tokenOrHash, 0)
}

func (s *Service) VerifyReceiptAtHeight(ctx context.Context, tokenOrHash string, maxBlockHeight int64) (*ReceiptVerification, error) {
	return s.VerifyReceiptAuthorized(ctx, tokenOrHash, maxBlockHeight, ownerPrincipal())
}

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
	if cachedVer, ok := auditring.VerifyPaidReceipt(ctx, auditring.VerifyPaidReceiptInput{
		DB: s.db, TokenOrHash: tokenOrHash, MaxBlockHeight: maxBlockHeight, Principal: principal,
		IsOperator: isOperatorPrincipal(principal), CheckpointFn: s.GetIssuerCheckpoint, FailDetailFn: auditVerifyFailureDetail,
	}); ok {
		return cachedVer, nil
	}
	return ver, nil
}
