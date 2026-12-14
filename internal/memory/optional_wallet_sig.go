package memory

import (
	"context"
	"errors"
	"strings"
	"time"
)

var (
	// optionalClientSigTimeout bounds best-effort secondary BRC-100 signatures (such as
	// `[1, "authz decision"]` or `[1, "nektar"]`) when running in external BSV Desktop
	// (`walletMode: "client"`) mode so an ungranted DPACP protocol permission can never
	// stall `Adjudicate`, `AssertFact`, `CommitRules`, or `ExportLawBookZip`.
	optionalClientSigTimeout = 1500 * time.Millisecond

	// optionalClientSigCooldown suppresses repeated stalled probes against an ungranted
	// external BSV Desktop protocol for a brief window while still automatically picking
	// up the permission once the user grants it in BSV Desktop.
	optionalClientSigCooldown = 60 * time.Second

	errOptionalClientSigDeferred = errors.New("memory: optional BSV Desktop protocol signature deferred")
)

func (s *Service) runOptionalClientWalletSig(ctx context.Context, protocol string, fn func(callCtx context.Context) error) error {
	if s == nil || s.port == nil || s.port.WalletInterface() == nil {
		return errors.New("memory: wallet interface unavailable")
	}
	if !strings.EqualFold(strings.TrimSpace(s.port.WalletMode()), "client") {
		return fn(ctx)
	}
	return s.runBoundedOptionalSig(ctx, s.port.IdentityPubHex()+"|"+protocol, optionalClientSigTimeout, optionalClientSigCooldown, fn)
}

func (s *Service) runBoundedOptionalSig(
	ctx context.Context,
	cacheKey string,
	timeout time.Duration,
	cooldown time.Duration,
	fn func(callCtx context.Context) error,
) error {
	now := time.Now()
	s.optSigMu.Lock()
	if until, ok := s.optSigCooldown[cacheKey]; ok && now.Before(until) {
		s.optSigMu.Unlock()
		return errOptionalClientSigDeferred
	}
	s.optSigMu.Unlock()

	callCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	err := fn(callCtx)
	s.optSigMu.Lock()
	if err != nil {
		if s.optSigCooldown == nil {
			s.optSigCooldown = make(map[string]time.Time)
		}
		if cooldown > 0 {
			s.optSigCooldown[cacheKey] = time.Now().Add(cooldown)
		}
	} else if s.optSigCooldown != nil {
		delete(s.optSigCooldown, cacheKey)
	}
	s.optSigMu.Unlock()
	return err
}
