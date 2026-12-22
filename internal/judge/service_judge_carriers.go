package judge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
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

// PublishLawBookReleaseCarrier exports a shard's Public zone (0) as a free signed .zip Law Book and publishes an nk\x02 carrier.
func (s *Service) PublishLawBookReleaseCarrier(ctx context.Context, shard string, priceSats uint64) (*bstack.SignedLawBookRelease, string, []byte, error) {
	if s == nil || s.port == nil {
		return nil, "", nil, errors.New("memory: chain port required")
	}
	if priceSats > 0 {
		return nil, "", nil, errors.New("memory: commercial .zip Law Book selling is disabled; use Live Pay-Per-Answer BRC-105 Oracles")
	}
	exportKR, err := s.IssueOwnerKeyRing(ctx, shard, 1, 0, []int{0}, nil)
	if err != nil {
		return nil, "", nil, err
	}
	zipBytes, man, err := s.ExportLawBookZip(ctx, shard, exportKR)
	if err != nil {
		return nil, "", nil, err
	}
	bstoreHash := ""
	if s.objects != nil {
		if h, sErr := s.StoreArtifactInBstore(zipBytes); sErr == nil {
			bstoreHash = h
		}
	}
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, "", nil, errors.New("memory: BRC-100 identity pubkey unavailable")
	}
	relID, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, "", nil, err
	}
	netTok := bstack.NetTopicToken(s.port.Network())
	ad := bstack.LawBookReleaseAd{
		ReleaseID:     relID,
		Pub:           pubHex,
		Net:           s.port.Network(),
		Shard:         man.Shard,
		ABoxRoot:      man.ABoxRoot,
		RulesRoot:     man.RulesRoot,
		PolicyRoot:    man.PolicyRoot,
		BstoreHashHex: bstoreHash,
		PriceSats:     priceSats,
		Exp:           time.Now().Add(24 * time.Hour).UnixMilli(),
	}
	rawCBOR, err := ad.EncodeCanonicalCBOR()
	if err != nil {
		return nil, "", nil, err
	}
	sigHex, err := bstack.SignArtifactRawWithWallet(ctx, s.port.WalletInterface(), ad.DomainTag(), rawCBOR)
	if err != nil {
		return nil, "", nil, err
	}
	signed := bstack.SignedLawBookRelease{Release: ad, Sig: sigHex, RawCBOR: rawCBOR}
	mp, err := bstack.NewLawBookReleasePayload(signed)
	if err != nil {
		return nil, "", nil, err
	}
	topic := fmt.Sprintf("tm_nektar_%s_%s", netTok, bstack.LaneNibble(man.Shard))
	beef, err := s.MintAndPublishMarketCarrier(ctx, topic, mp)
	if err != nil {
		return nil, "", nil, err
	}
	return &signed, topic, beef, nil
}

// PublishAdjudicationHeadCarrier signs the latest AdjudicationTransition on shard and broadcasts it.
func (s *Service) PublishAdjudicationHeadCarrier(ctx context.Context, shard string) (*bstack.SignedAdjudicationHead, string, []byte, error) {
	if s == nil || s.port == nil {
		return nil, "", nil, errors.New("memory: chain port required")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	list, err := s.ListAdjudicationTransitions(sh)
	if err != nil || len(list) == 0 {
		return nil, "", nil, fmt.Errorf("memory: no adjudication transitions on shard %q", sh)
	}
	tip := list[len(list)-1]
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, "", nil, errors.New("memory: BRC-100 identity pubkey unavailable")
	}
	ad := bstack.AdjudicationHeadAd{
		Pub:               pubHex,
		Net:               s.port.Network(),
		Shard:             sh,
		Seq:               int64(tip.Seq), // #nosec G115 -- monotonic step counter
		PostStateRoot:     tip.PostStateRoot,
		RulesRoot:         tip.RulesRoot,
		PolicyRoot:        tip.PolicyRoot,
		ClearanceRoot:     tip.ClearanceRoot,
		RevocationSMTRoot: tip.RevocationSMTRoot,
		Verdict:           string(tip.Verdict),
		AnchorTxID:        tip.AnchorTxID,
		Exp:               time.Now().Add(24 * time.Hour).UnixMilli(),
	}
	rawCBOR, err := ad.EncodeCanonicalCBOR()
	if err != nil {
		return nil, "", nil, err
	}
	sigHex, err := bstack.SignArtifactRawWithWallet(ctx, s.port.WalletInterface(), ad.DomainTag(), rawCBOR)
	if err != nil {
		return nil, "", nil, err
	}
	signed := bstack.SignedAdjudicationHead{Head: ad, Sig: sigHex, RawCBOR: rawCBOR}
	mp, err := bstack.NewAdjudicationHeadPayload(signed)
	if err != nil {
		return nil, "", nil, err
	}
	topic := fmt.Sprintf("tm_nektar_%s_%s", bstack.NetTopicToken(s.port.Network()), bstack.LaneNibble(sh))
	beef, err := s.MintAndPublishMarketCarrier(ctx, topic, mp)
	if err != nil {
		return nil, "", nil, err
	}
	return &signed, topic, beef, nil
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
) ([]core.CanonicalTransition, error) {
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
	steps := make([]core.CanonicalTransition, 0, len(sessRecs))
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
	bySession := make(map[string][]core.CanonicalTransition)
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
