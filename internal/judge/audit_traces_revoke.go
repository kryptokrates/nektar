package judge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/protocol"
)

// RevokeBorgMemberAndRotateEpoch removes memberPubHex from groupID, records SMT revocation,
// rotates the CLKA GGM lattice epoch, and marks affected access passes revoked.
func (s *Service) RevokeBorgMemberAndRotateEpoch(ctx context.Context, groupID, shard, memberPubHex string) (uint64, string, error) {
	if s == nil {
		return 0, "", errors.New("memory: nil service")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return 0, "", err
	}
	cleanMember := strings.ToLower(strings.TrimSpace(memberPubHex))
	if _, _, err := core.ParseFastStrictPubKey(cleanMember); err != nil {
		return 0, "", fmt.Errorf("memory: invalid memberPubHex: %w", err)
	}
	if gid := strings.TrimSpace(groupID); gid != "" && s.groups != nil {
		if _, err := s.groups.RevokeMember(gid, cleanMember); err != nil {
			return 0, "", err
		}
	}
	smtRoot, err := s.RevokeKey(ctx, cleanMember, "borg_member_revoked")
	if err != nil {
		return 0, "", err
	}
	newEpoch, err := s.RotateLatticeEpoch(sh)
	if err != nil {
		return 0, "", err
	}
	s.MarkAccessPassesRevokedByMember(sh, cleanMember, "")
	return newEpoch, smtRoot, nil
}

type auditTraceAccumulator struct {
	principal       policy.Principal
	allowUnanchored bool
	seenTraceKeys   map[string]bool
	traceEv         map[string]AuditFragmentEvidence
}

func (s *Service) collectCleanAuditSessionSteps(
	ctx context.Context,
	space, sessID string,
	acc *auditTraceAccumulator,
) ([]protocol.CanonicalTransition, error) {
	sessRecs, sErr := s.db.ListSessionTraces(space, sessID, 256)
	if sErr != nil {
		return nil, sErr
	}
	if len(sessRecs) == 0 {
		return nil, nil
	}
	for _, sr := range sessRecs {
		if sr.Level >= LockedNoteLevel {
			return nil, nil
		}
	}
	steps := make([]protocol.CanonicalTransition, 0, len(sessRecs))
	for _, sr := range sessRecs {
		evKey := fmt.Sprintf("%s#%d", sr.Shard, sr.Seq)
		if !acc.seenTraceKeys[evKey] {
			ev, eErr := s.buildAuditFragmentEvidence(ctx, reasoning.FragmentRef{Shard: sr.Shard, Seq: sr.Seq}, acc.principal, acc.allowUnanchored)
			if eErr != nil {
				return nil, eErr
			}
			ev.RecordClass = core.RecordClassTrace
			acc.seenTraceKeys[evKey] = true
			acc.traceEv[evKey] = ev
		}
		ct, oErr := s.OpenTraceTransition(ctx, sr, acc.principal)
		if oErr != nil {
			return nil, oErr
		}
		steps = append(steps, ct)
	}
	return steps, nil
}

func (s *Service) populateAuditExecutionTraces(ctx context.Context, bundle *AuditBundle, principal policy.Principal, allowUnanchored bool) error {
	if s == nil || s.db == nil || bundle == nil {
		return nil
	}
	acc := &auditTraceAccumulator{
		principal:       principal,
		allowUnanchored: allowUnanchored,
		seenTraceKeys:   make(map[string]bool),
		traceEv:         make(map[string]AuditFragmentEvidence),
	}
	bySession := make(map[string][]protocol.CanonicalTransition)
	sessionsToLoad := make(map[string]string)

	for _, citeRef := range bundle.Receipt.FragmentRefs {
		if IsSystemShard(citeRef.Shard) {
			continue
		}
		lineageRecs, err := s.db.GetNoteLineage(citeRef.Shard, citeRef.Seq, 32)
		if err != nil {
			continue
		}
		for _, lr := range lineageRecs {
			if lr.Level < LockedNoteLevel && lr.SessionID != "" {
				sessionsToLoad[lr.Shard+"\x00"+lr.SessionID] = lr.Shard
			}
		}
	}
	for sk, sp := range sessionsToLoad {
		sessID := strings.SplitN(sk, "\x00", 2)[1]
		steps, err := s.collectCleanAuditSessionSteps(ctx, sp, sessID, acc)
		if err != nil {
			return err
		}
		if len(steps) > 0 {
			bySession[sp+":"+sessID] = steps
		}
	}
	if len(bySession) > 0 {
		bundle.ExecutionTraces = bySession
		bundle.TraceEvidence = acc.traceEv
	}
	return nil
}
