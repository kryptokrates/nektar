package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	cascadeSubscribersKVKey   = "cascade_subscribers_v1"
	cascadeUpstreamsKVKey     = "cascade_upstreams_v1"
	cascadeAppliedRemoteKVKey = "cascade_applied_remote_v1"
	maxCascadeSubscribers     = 1024
	maxPinnedCascadeUpstreams = 512
	maxAppliedRemoteCascades  = 2048
)

// ErrUnauthorizedCascadeSender indicates an incoming cross-peer cascade notice came from a sender
// not pinned as the verified owner/seller of any locally imported Memory.
var ErrUnauthorizedCascadeSender = errors.New("memory: unauthorized cascade sender (not pinned as upstream owner)")

// CascadeSubscriber describes a downstream peer that imported or purchased a local Memory
// and should receive BRC-169 + BRC-78 `bbox` `"cascade"` notifications on premise updates.
type CascadeSubscriber struct {
	Shard          string   `json:"shard"`
	GenesisShardID string   `json:"genesisShardId,omitempty"`
	RecipientPub   string   `json:"recipientPub"`
	BboxOffice     string   `json:"bboxOffice,omitempty"`
	RelayHosts     []string `json:"relayHosts,omitempty"`
	AllowTextSync  bool     `json:"allowTextSync"`
	Source         string   `json:"source,omitempty"`
	UpdatedAt      int64    `json:"updatedAt"`
}

// PinnedCascadeUpstream records the verified BRC-100 OwnerPub and fragment coordinate mapping
// for a foreign `.nkt` Capsule or Market shard imported into LocalShard.
type PinnedCascadeUpstream struct {
	LocalShard       string           `json:"localShard"`
	UpstreamRepo     string           `json:"upstreamRepo"`
	GenesisShardID   string           `json:"genesisShardId,omitempty"`
	OwnerPub         string           `json:"ownerPub"`
	OriginSeqToLocal map[int64]int64  `json:"originSeqToLocal,omitempty"`
	OriginHDPToLocal map[string]int64 `json:"originHdpToLocal,omitempty"`
	UpdatedAt        int64            `json:"updatedAt"`
}

// CascadeNoticeDispatcher delivers a cross-peer `bbox` `"cascade"` notice over LightBSV `tm_bbox_<office>`.
type CascadeNoticeDispatcher func(ctx context.Context, sub CascadeSubscriber, spec bstack.BboxCascadeNoticeSpec) error

// CascadeSubDispatcher delivers an outbound `bbox` `"cascade_sub"` watcher registration to an upstream author.
type CascadeSubDispatcher func(ctx context.Context, upstreamPub string, spec bstack.BboxCascadeSubSpec) error

// SetCascadeNetworkDispatchers wires the LightBSV `tm_bbox_<office>` transport callbacks used for
// multi-hop offline cascade propagation and capsule watcher subscriptions.
func (s *Service) SetCascadeNetworkDispatchers(noticeFn CascadeNoticeDispatcher, subFn CascadeSubDispatcher) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cascadeNoticeDispatch = noticeFn
	s.cascadeSubDispatch = subFn
	s.mu.Unlock()
}

func (s *Service) getCascadeNetworkDispatchers() (CascadeNoticeDispatcher, CascadeSubDispatcher) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	nFn, sFn := s.cascadeNoticeDispatch, s.cascadeSubDispatch
	s.mu.RUnlock()
	return nFn, sFn
}

func (s *Service) resolveLocalShardGenesisID(shard string) string {
	if s == nil || s.db == nil || strings.TrimSpace(shard) == "" {
		return ""
	}
	if br, err := s.db.GetMemBranch(shard, memrepo.DefaultBranch); err == nil && br.GenesisShardID != "" {
		return br.GenesisShardID
	}
	return ""
}

// RegisterCascadeSubscriber upserts a downstream peer watcher for shard (or resolves shard by GenesisShardID).
func (s *Service) RegisterCascadeSubscriber(sub CascadeSubscriber) (CascadeSubscriber, error) {
	if s == nil || s.db == nil {
		return CascadeSubscriber{}, errors.New("memory: store unavailable")
	}
	pub := strings.ToLower(strings.TrimSpace(sub.RecipientPub))
	if _, _, err := core.ParseStrictCompressedPubKey(pub); err != nil {
		return CascadeSubscriber{}, fmt.Errorf("memory: invalid cascade subscriber pubkey: %w", err)
	}
	if s.port != nil && strings.EqualFold(pub, s.port.IdentityPubHex()) {
		return CascadeSubscriber{}, errors.New("memory: cannot register self as remote cascade subscriber")
	}
	shard := strings.TrimSpace(sub.Shard)
	genID := strings.TrimSpace(sub.GenesisShardID)
	if shard == "" && genID != "" {
		shard = s.findLocalShardByGenesisID(genID)
	}
	if shard == "" {
		return CascadeSubscriber{}, errors.New("memory: subscriber shard or known genesisShardId required")
	}
	if err := ValidateShardName(shard, false); err != nil {
		return CascadeSubscriber{}, err
	}
	if genID == "" {
		genID = s.resolveLocalShardGenesisID(shard)
	}
	now := time.Now().Unix()
	clean := CascadeSubscriber{
		Shard:          shard,
		GenesisShardID: genID,
		RecipientPub:   pub,
		BboxOffice:     strings.TrimSpace(sub.BboxOffice),
		RelayHosts:     dedupCascadeHosts(sub.RelayHosts),
		AllowTextSync:  sub.AllowTextSync,
		Source:         strings.TrimSpace(sub.Source),
		UpdatedAt:      now,
	}

	s.cascadeMu.Lock()
	defer s.cascadeMu.Unlock()

	var list []CascadeSubscriber
	_, _ = s.db.GetJSON(cascadeSubscribersKVKey, &list)
	replaced := false
	for i := range list {
		if strings.EqualFold(list[i].RecipientPub, pub) &&
			(strings.EqualFold(list[i].Shard, shard) || (genID != "" && list[i].GenesisShardID == genID)) {
			if len(clean.RelayHosts) == 0 {
				clean.RelayHosts = list[i].RelayHosts
			}
			if clean.BboxOffice == "" {
				clean.BboxOffice = list[i].BboxOffice
			}
			list[i] = clean
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, clean)
		if len(list) > maxCascadeSubscribers {
			list = list[len(list)-maxCascadeSubscribers:]
		}
	}
	if err := s.db.SetJSON(cascadeSubscribersKVKey, list); err != nil {
		return CascadeSubscriber{}, err
	}
	return clean, nil
}

func (s *Service) findLocalShardByGenesisID(genID string) string {
	if s == nil || s.db == nil || genID == "" {
		return ""
	}
	shards, err := s.db.ListShards()
	if err != nil {
		return ""
	}
	for _, sh := range shards {
		if IsSystemShard(sh) {
			continue
		}
		if br, bErr := s.db.GetMemBranch(sh, memrepo.DefaultBranch); bErr == nil && br.GenesisShardID == genID {
			return sh
		}
	}
	return ""
}

// ListCascadeSubscribers returns downstream watchers registered for shard (or all shards when shard == "").
func (s *Service) ListCascadeSubscribers(shard string) []CascadeSubscriber {
	if s == nil || s.db == nil {
		return nil
	}
	shard = strings.TrimSpace(shard)
	genID := s.resolveLocalShardGenesisID(shard)

	s.cascadeMu.Lock()
	var list []CascadeSubscriber
	_, _ = s.db.GetJSON(cascadeSubscribersKVKey, &list)
	s.cascadeMu.Unlock()

	if shard == "" {
		return list
	}
	var out []CascadeSubscriber
	for _, sub := range list {
		if strings.EqualFold(sub.Shard, shard) || (genID != "" && sub.GenesisShardID == genID) {
			out = append(out, sub)
		}
	}
	return out
}

// PinCascadeUpstream records or merges the verified upstream OwnerPub and origin coordinate mappings
// for an imported foreign `.nkt` Capsule or purchased Market Memory.
func (s *Service) PinCascadeUpstream(pin PinnedCascadeUpstream) error {
	if s == nil || s.db == nil {
		return errors.New("memory: store unavailable")
	}
	ownerPub := strings.ToLower(strings.TrimSpace(pin.OwnerPub))
	if _, _, err := core.ParseStrictCompressedPubKey(ownerPub); err != nil {
		return fmt.Errorf("memory: invalid upstream owner pubkey: %w", err)
	}
	localShard := strings.TrimSpace(pin.LocalShard)
	if err := ValidateShardName(localShard, false); err != nil {
		return err
	}
	upRepo := strings.TrimSpace(pin.UpstreamRepo)
	if upRepo == "" {
		upRepo = localShard
	}
	now := time.Now().Unix()

	s.cascadeMu.Lock()
	defer s.cascadeMu.Unlock()

	var list []PinnedCascadeUpstream
	_, _ = s.db.GetJSON(cascadeUpstreamsKVKey, &list)
	merged := false
	for i := range list {
		sameLocal := strings.EqualFold(list[i].LocalShard, localShard) && strings.EqualFold(list[i].OwnerPub, ownerPub)
		sameSource := (pin.GenesisShardID != "" && list[i].GenesisShardID == pin.GenesisShardID) ||
			strings.EqualFold(list[i].UpstreamRepo, upRepo)
		if sameLocal && sameSource {
			if list[i].OriginSeqToLocal == nil {
				list[i].OriginSeqToLocal = make(map[int64]int64)
			}
			for k, v := range pin.OriginSeqToLocal {
				if k > 0 && v > 0 {
					list[i].OriginSeqToLocal[k] = v
				}
			}
			if list[i].OriginHDPToLocal == nil {
				list[i].OriginHDPToLocal = make(map[string]int64)
			}
			for k, v := range pin.OriginHDPToLocal {
				if hk := strings.ToLower(strings.TrimSpace(k)); hk != "" && v > 0 {
					list[i].OriginHDPToLocal[hk] = v
				}
			}
			if pin.GenesisShardID != "" {
				list[i].GenesisShardID = pin.GenesisShardID
			}
			list[i].UpdatedAt = now
			merged = true
			break
		}
	}
	if !merged {
		seqMap := make(map[int64]int64, len(pin.OriginSeqToLocal))
		for k, v := range pin.OriginSeqToLocal {
			if k > 0 && v > 0 {
				seqMap[k] = v
			}
		}
		hdpMap := make(map[string]int64, len(pin.OriginHDPToLocal))
		for k, v := range pin.OriginHDPToLocal {
			if hk := strings.ToLower(strings.TrimSpace(k)); hk != "" && v > 0 {
				hdpMap[hk] = v
			}
		}
		list = append(list, PinnedCascadeUpstream{
			LocalShard:       localShard,
			UpstreamRepo:     upRepo,
			GenesisShardID:   strings.TrimSpace(pin.GenesisShardID),
			OwnerPub:         ownerPub,
			OriginSeqToLocal: seqMap,
			OriginHDPToLocal: hdpMap,
			UpdatedAt:        now,
		})
		if len(list) > maxPinnedCascadeUpstreams {
			list = list[len(list)-maxPinnedCascadeUpstreams:]
		}
	}
	return s.db.SetJSON(cascadeUpstreamsKVKey, list)
}

// ListPinnedCascadeUpstreams returns all pinned upstream capsule/market authorities.
func (s *Service) ListPinnedCascadeUpstreams() []PinnedCascadeUpstream {
	if s == nil || s.db == nil {
		return nil
	}
	s.cascadeMu.Lock()
	var list []PinnedCascadeUpstream
	_, _ = s.db.GetJSON(cascadeUpstreamsKVKey, &list)
	s.cascadeMu.Unlock()
	return list
}

func (s *Service) registerForeignCapsuleImportCascade(
	ctx context.Context,
	targetRepo string,
	capObj *memrepo.MemoryCapsule,
	seqMap map[int64]int64,
	hdpMap map[string]int64,
) {
	if s == nil || capObj == nil {
		return
	}
	ownerPub := strings.ToLower(strings.TrimSpace(capObj.OwnerPub))
	if ownerPub == "" {
		ownerPub = strings.ToLower(strings.TrimSpace(capObj.GenesisPub))
	}
	if ownerPub == "" && len(capObj.Commits) > 0 {
		ownerPub = strings.ToLower(strings.TrimSpace(capObj.Commits[len(capObj.Commits)-1].AuthorPub))
	}
	if ownerPub == "" || (s.port != nil && strings.EqualFold(ownerPub, s.port.IdentityPubHex())) {
		return
	}
	upRepo := strings.TrimSpace(capObj.Repo)
	if upRepo == "" {
		upRepo = targetRepo
	}
	if err := s.PinCascadeUpstream(PinnedCascadeUpstream{
		LocalShard:       targetRepo,
		UpstreamRepo:     upRepo,
		GenesisShardID:   capObj.GenesisShardID,
		OwnerPub:         ownerPub,
		OriginSeqToLocal: seqMap,
		OriginHDPToLocal: hdpMap,
	}); err != nil {
		log.Printf("memory: pin foreign capsule upstream %s: %v", targetRepo, err)
		return
	}
	_, subFn := s.getCascadeNetworkDispatchers()
	if subFn != nil {
		subSpec := bstack.BboxCascadeSubSpec{
			UpstreamRepo:   upRepo,
			GenesisShardID: capObj.GenesisShardID,
			AllowTextSync:  true,
		}
		if err := subFn(ctx, ownerPub, subSpec); err != nil {
			log.Printf("memory: queue cascade_sub for %s -> %s: %v", upRepo, ownerPub[:min(12, len(ownerPub))], err)
		}
	}
}

func (s *Service) dispatchOutboundCascadeForSupersession(
	ctx context.Context,
	in RememberInput,
	newPremise store.FragmentRecord,
	newPremiseText string,
	resolvedRefines []core.RefinementEdge,
	now int64,
) {
	noticeFn, _ := s.getCascadeNetworkDispatchers()
	if noticeFn == nil || IsSystemShard(newPremise.Shard) {
		return
	}
	nextHop := in.cascadeNetHop + 1
	if nextHop > bstack.MaxNetworkCascadeHops {
		return
	}
	subs := s.ListCascadeSubscribers(newPremise.Shard)
	if len(subs) == 0 {
		return
	}
	targets := collectSupersededPremiseTargets(in, resolvedRefines)
	if len(targets) == 0 {
		return
	}

	selfPub := ""
	if s.port != nil {
		selfPub = strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	}
	visited := append([]string(nil), in.cascadeVisited...)
	if selfPub != "" && !slices.Contains(visited, selfPub) {
		visited = append(visited, selfPub)
	}
	genID := s.resolveLocalShardGenesisID(newPremise.Shard)
	callerPub := selfPub
	openOpts := openPlaintextOpts{principal: ownerPrincipal(), callerPub: callerPub}

	for _, tgt := range targets {
		if !strings.EqualFold(tgt.shard, newPremise.Shard) {
			continue
		}
		oldPremRec, err := s.db.GetFragment(tgt.shard, tgt.seq)
		if err != nil {
			continue
		}
		var delta premiseEntityDelta
		if oldPt, ok := s.openFragmentPlaintext(ctx, oldPremRec, openOpts); ok && len(oldPt) > 0 && newPremiseText != "" {
			if d, dOK := extractPremiseDelta(string(oldPt), newPremiseText); dOK {
				delta = d
			}
		}
		originID := strings.TrimSpace(in.cascadeOriginID)
		if originID == "" {
			sum := sha256.Sum256(fmt.Appendf(nil, "cascade:%s:%s:%d:%d:%s:%d",
				selfPub, newPremise.Shard, oldPremRec.Seq, newPremise.Seq, newPremise.HDP, now))
			originID = hex.EncodeToString(sum[:])
		}
		for _, sub := range subs {
			if slices.Contains(visited, strings.ToLower(sub.RecipientPub)) {
				continue
			}
			spec := buildSubscriberCascadeSpec(sub, originID, nextHop, genID, oldPremRec, newPremise, newPremiseText, delta, tgt.kind, visited)
			if dErr := noticeFn(ctx, sub, spec); dErr != nil {
				log.Printf("memory: dispatch outbound cascade %s#%d->%d to %s: %v",
					newPremise.Shard, oldPremRec.Seq, newPremise.Seq, sub.RecipientPub[:min(12, len(sub.RecipientPub))], dErr)
			}
		}
	}
}

func buildSubscriberCascadeSpec(
	sub CascadeSubscriber,
	originID string,
	hopDepth int,
	genID string,
	oldPremRec, newPremise store.FragmentRecord,
	newPremiseText string,
	delta premiseEntityDelta,
	triggerKind core.RefinementKind,
	visited []string,
) bstack.BboxCascadeNoticeSpec {
	spec := bstack.BboxCascadeNoticeSpec{
		Status:         "needs_review",
		OriginEventID:  originID,
		HopDepth:       hopDepth,
		GenesisShardID: maxNonEmptyStr(genID, sub.GenesisShardID),
		PremiseShard:   newPremise.Shard,
		OldPremiseSeq:  oldPremRec.Seq,
		NewPremiseSeq:  newPremise.Seq,
		OldPremiseHDP:  oldPremRec.HDP,
		NewPremiseHDP:  newPremise.HDP,
		CommitHash:     newPremise.CommitHash,
		VisitedPubs:    visited,
	}
	trimmed := strings.TrimSpace(newPremiseText)
	if triggerKind == core.RefinementContradicts {
		spec.Summary = "Upstream premise contradicted by author"
		spec.Reason = "upstream premise was marked contradicted"
		return spec
	}
	if !sub.AllowTextSync || trimmed == "" || len(trimmed) > bstack.MaxCascadePremiseTextBytes {
		spec.Summary = "Upstream premise updated by author"
		spec.Reason = "upstream premise updated (fetch latest capsule to review)"
		return spec
	}
	sr := policy.Scrub(trimmed)
	if sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0 {
		spec.Summary = "Upstream premise updated by author"
		spec.Reason = "upstream premise updated (payload withheld by secret scrubber)"
		return spec
	}
	cleanText := trimmed
	if sr.SanitizedText != "" {
		cleanText = sr.SanitizedText
	}
	spec.Status = "updated"
	spec.NewPremiseText = cleanText
	spec.OldEntity = delta.OldEntity
	spec.NewEntity = delta.NewEntity
	spec.Summary = truncateCascadeSummary(cleanText)
	return spec
}

// ApplyRemoteCascadeNotice authenticates an incoming cross-peer `bbox` `"cascade"` notice against
// locally pinned upstream capsule/deal authorities, supersedes or flags the tracked local premise,
// triggers local AORG dependent-note re-derivation, and propagates transitive Hop+1 notices.
func (s *Service) ApplyRemoteCascadeNotice(
	ctx context.Context,
	fromPubHex string,
	spec bstack.BboxCascadeNoticeSpec,
) ([]CascadeEvent, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("memory: store unavailable")
	}
	senderPub := strings.ToLower(strings.TrimSpace(fromPubHex))
	if _, _, err := core.ParseStrictCompressedPubKey(senderPub); err != nil {
		return nil, fmt.Errorf("memory: invalid cascade sender pubkey: %w", err)
	}
	if spec.HopDepth <= 0 || spec.HopDepth > bstack.MaxNetworkCascadeHops {
		return nil, fmt.Errorf("memory: invalid remote cascade hopDepth %d", spec.HopDepth)
	}
	selfPub := ""
	if s.port != nil {
		selfPub = strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	}
	if selfPub != "" && (strings.EqualFold(senderPub, selfPub) || slices.Contains(spec.VisitedPubs, selfPub)) {
		return nil, nil
	}

	matches := s.findAuthorizedPinnedUpstreams(senderPub, spec)
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: sender=%s repo=%s genesis=%s",
			ErrUnauthorizedCascadeSender, senderPub, spec.PremiseShard, spec.GenesisShardID)
	}

	dedupKey := fmt.Sprintf("%s|%s|%s|%d|%d",
		senderPub, strings.ToLower(strings.TrimSpace(spec.OriginEventID)),
		strings.ToLower(strings.TrimSpace(spec.PremiseShard)), spec.OldPremiseSeq, spec.NewPremiseSeq)
	if !s.claimRemoteCascadeOnce(dedupKey) {
		return nil, nil
	}

	var allEvents []CascadeEvent
	for _, pin := range matches {
		evs, err := s.applyRemoteCascadeForPin(ctx, senderPub, pin, spec)
		if err != nil {
			log.Printf("memory: apply remote cascade on %s from %s: %v", pin.LocalShard, senderPub[:min(12, len(senderPub))], err)
			continue
		}
		allEvents = append(allEvents, evs...)
	}
	return allEvents, nil
}

func (s *Service) findAuthorizedPinnedUpstreams(senderPub string, spec bstack.BboxCascadeNoticeSpec) []PinnedCascadeUpstream {
	pins := s.ListPinnedCascadeUpstreams()
	var out []PinnedCascadeUpstream
	for _, p := range pins {
		if !strings.EqualFold(p.OwnerPub, senderPub) {
			continue
		}
		if spec.GenesisShardID != "" && p.GenesisShardID != "" {
			if p.GenesisShardID == spec.GenesisShardID {
				out = append(out, p)
			}
			continue
		}
		if strings.EqualFold(p.UpstreamRepo, spec.PremiseShard) || strings.EqualFold(p.LocalShard, spec.PremiseShard) {
			out = append(out, p)
		}
	}
	return out
}

func (s *Service) claimRemoteCascadeOnce(dedupKey string) bool {
	s.cascadeMu.Lock()
	defer s.cascadeMu.Unlock()

	var seen map[string]int64
	_, _ = s.db.GetJSON(cascadeAppliedRemoteKVKey, &seen)
	if seen == nil {
		seen = make(map[string]int64)
	}
	if _, exists := seen[dedupKey]; exists {
		return false
	}
	now := time.Now().Unix()
	if len(seen) >= maxAppliedRemoteCascades {
		for k := range seen {
			delete(seen, k)
			if len(seen) <= maxAppliedRemoteCascades*3/4 {
				break
			}
		}
	}
	seen[dedupKey] = now
	_ = s.db.SetJSON(cascadeAppliedRemoteKVKey, seen)
	return true
}

func (s *Service) resolvePinnedLocalPremiseSeq(pin PinnedCascadeUpstream, spec bstack.BboxCascadeNoticeSpec) int64 {
	var localSeq int64
	if hdp := strings.ToLower(strings.TrimSpace(spec.OldPremiseHDP)); hdp != "" && pin.OriginHDPToLocal != nil {
		localSeq = pin.OriginHDPToLocal[hdp]
	}
	if localSeq <= 0 && spec.OldPremiseSeq > 0 && pin.OriginSeqToLocal != nil {
		localSeq = pin.OriginSeqToLocal[spec.OldPremiseSeq]
	}
	if localSeq <= 0 {
		return 0
	}
	return s.walkActiveSupersededTip(pin.LocalShard, localSeq)
}

func (s *Service) walkActiveSupersededTip(shard string, startSeq int64) int64 {
	cur := startSeq
	for range 16 {
		rec, err := s.db.GetFragment(shard, cur)
		if err != nil {
			return cur
		}
		children, cErr := s.db.ListAORGChildren(shard, cur, rec.HDP)
		if cErr != nil || len(children) == 0 {
			return cur
		}
		var next int64
		for _, ch := range children {
			if core.RefinementKind(ch.Kind) == core.RefinementSupersedes && strings.EqualFold(ch.FromShard, shard) && ch.FromSeq > next {
				next = ch.FromSeq
			}
		}
		if next <= 0 || next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

func (s *Service) applyRemoteCascadeForPin(
	ctx context.Context,
	senderPub string,
	pin PinnedCascadeUpstream,
	spec bstack.BboxCascadeNoticeSpec,
) ([]CascadeEvent, error) {
	localPremiseSeq := s.resolvePinnedLocalPremiseSeq(pin, spec)
	if localPremiseSeq <= 0 {
		return nil, fmt.Errorf("unmapped upstream premise seq=%d hdp=%s in %s", spec.OldPremiseSeq, spec.OldPremiseHDP, pin.LocalShard)
	}
	oldLocalRec, err := s.db.GetFragment(pin.LocalShard, localPremiseSeq)
	if err != nil {
		return nil, err
	}

	nextText := strings.TrimSpace(spec.NewPremiseText)
	if spec.Status != "updated" || nextText == "" || policy.ScanInboundKnowledge(nextText).Quarantined {
		reason := strings.TrimSpace(spec.Reason)
		if reason == "" {
			reason = "upstream source premise changed — review dependent notes"
		}
		return s.emitRemoteInvalidationNeedsReview(ctx, oldLocalRec, spec, reason), nil
	}

	nextVisited := append([]string(nil), spec.VisitedPubs...)
	if !slices.Contains(nextVisited, senderPub) {
		nextVisited = append(nextVisited, senderPub)
	}
	originID := strings.TrimSpace(spec.OriginEventID)
	if originID == "" {
		sum := sha256.Sum256(fmt.Appendf(nil, "remote:%s:%s:%d:%d", senderPub, spec.PremiseShard, spec.OldPremiseSeq, spec.NewPremiseSeq))
		originID = hex.EncodeToString(sum[:])
	}

	remRes, err := s.Remember(ctx, RememberInput{
		Shard:           pin.LocalShard,
		Path:            oldLocalRec.Path,
		MediaType:       oldLocalRec.MediaType,
		Text:            nextText,
		CommitMessage:   fmt.Sprintf("Upstream cascade update (%s#%d -> #%d)", pin.UpstreamRepo, spec.OldPremiseSeq, spec.NewPremiseSeq),
		Source:          "cascade:" + senderPub[:min(16, len(senderPub))],
		Level:           oldLocalRec.Level,
		Class:           oldLocalRec.Class,
		Public:          oldLocalRec.Public,
		BorgGroup:       oldLocalRec.BorgGroup,
		Supersedes:      localPremiseSeq,
		Tainted:         true,
		cascadeOriginID: originID,
		cascadeNetHop:   spec.HopDepth,
		cascadeVisited:  nextVisited,
	})
	if err != nil {
		return nil, err
	}

	// Update pinned coordinate table so future upstream updates (v2 -> v3 -> v4) resolve O(1).
	seqUpdate := map[int64]int64{}
	if spec.NewPremiseSeq > 0 {
		seqUpdate[spec.NewPremiseSeq] = remRes.Seq
	}
	hdpUpdate := map[string]int64{remRes.HDP: remRes.Seq}
	if spec.NewPremiseHDP != "" {
		hdpUpdate[strings.ToLower(spec.NewPremiseHDP)] = remRes.Seq
	}
	_ = s.PinCascadeUpstream(PinnedCascadeUpstream{
		LocalShard:       pin.LocalShard,
		UpstreamRepo:     pin.UpstreamRepo,
		GenesisShardID:   pin.GenesisShardID,
		OwnerPub:         pin.OwnerPub,
		OriginSeqToLocal: seqUpdate,
		OriginHDPToLocal: hdpUpdate,
	})

	if len(remRes.CascadedDerivations) > 0 {
		return remRes.CascadedDerivations, nil
	}

	// Even when the recipient has no derived notes yet, record a local vault notification
	// so the Cascade Inbox Strip informs the user that an imported note was updated upstream.
	ev, _ := s.recordCascadeBboxAndAudit(ctx, bstack.BboxCascadeNoticeSpec{
		Status:        "updated",
		PremiseShard:  pin.LocalShard,
		OldPremiseSeq: localPremiseSeq,
		NewPremiseSeq: remRes.Seq,
		OldPremiseHDP: oldLocalRec.HDP,
		NewPremiseHDP: remRes.HDP,
		DerivedShard:  pin.LocalShard,
		OldDerivedSeq: localPremiseSeq,
		NewDerivedSeq: remRes.Seq,
		OldEntity:     spec.OldEntity,
		NewEntity:     spec.NewEntity,
		Summary:       truncateCascadeSummary(nextText),
		CommitHash:    remRes.CommitHash,
	}, "", time.Now().Unix())
	return []CascadeEvent{ev}, nil
}

func (s *Service) emitRemoteInvalidationNeedsReview(
	ctx context.Context,
	oldLocalRec store.FragmentRecord,
	spec bstack.BboxCascadeNoticeSpec,
	reason string,
) []CascadeEvent {
	now := time.Now().Unix()
	children, _ := s.db.ListAORGChildren(oldLocalRec.Shard, oldLocalRec.Seq, oldLocalRec.HDP)
	var events []CascadeEvent
	for _, ch := range children {
		if core.RefinementKind(ch.Kind) != core.RefinementDerivedFrom || IsSystemShard(ch.FromShard) {
			continue
		}
		depRec, err := s.db.GetFragment(ch.FromShard, ch.FromSeq)
		if err != nil || s.isFragmentDirectlySupersededOrForgotten(depRec) {
			continue
		}
		ev, _ := s.recordCascadeBboxAndAudit(ctx, bstack.BboxCascadeNoticeSpec{
			Status:        "needs_review",
			PremiseShard:  oldLocalRec.Shard,
			OldPremiseSeq: oldLocalRec.Seq,
			OldPremiseHDP: oldLocalRec.HDP,
			NewPremiseHDP: spec.NewPremiseHDP,
			DerivedShard:  depRec.Shard,
			OldDerivedSeq: depRec.Seq,
			NewDerivedSeq: depRec.Seq,
			Summary:        maxNonEmptyStr(spec.Summary, "Dependent note requires review"),
			Reason:        reason,
			CommitHash:    depRec.CommitHash,
		}, "", now)
		events = append(events, ev)
	}
	if len(events) > 0 {
		return events
	}
	ev, _ := s.recordCascadeBboxAndAudit(ctx, bstack.BboxCascadeNoticeSpec{
		Status:        "needs_review",
		PremiseShard:  oldLocalRec.Shard,
		OldPremiseSeq: oldLocalRec.Seq,
		OldPremiseHDP: oldLocalRec.HDP,
		NewPremiseHDP: spec.NewPremiseHDP,
		DerivedShard:  oldLocalRec.Shard,
		OldDerivedSeq: oldLocalRec.Seq,
		NewDerivedSeq: oldLocalRec.Seq,
		Summary:       maxNonEmptyStr(spec.Summary, "Imported premise changed upstream"),
		Reason:        reason,
		CommitHash:    oldLocalRec.CommitHash,
	}, "", now)
	return []CascadeEvent{ev}
}

func dedupCascadeHosts(hosts []string) []string {
	var out []string
	for _, h := range hosts {
		u := strings.TrimRight(strings.TrimSpace(h), "/")
		if u == "" || (!strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://")) {
			continue
		}
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func maxNonEmptyStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}
