package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"codeberg.org/TauCeti/mangle-go/ast"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// VerifyActiveKeyRingForCaller cryptographically verifies that `kr` is signed by this node's
// issuer key, is unexpired, matches `authenticatedCallerPub` when non-empty (holder-of-key),
// and has not been revoked (neither issuer, holder pubkey, nor clearance root) in the §19 SMT.
func (s *Service) VerifyActiveKeyRingForCaller(ctx context.Context, kr *lattice.KeyRing, authenticatedCallerPub string) error {
	if kr == nil {
		return ErrCredentialRequired
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return fmt.Errorf("memory: signing pubkey unavailable: %w", err)
	}
	issuerPubHex := hex.EncodeToString(signPub.Compressed())
	nowUnix := time.Now().Unix()
	if err := lattice.VerifyKeyRingSignatureAt(kr, issuerPubHex, nowUnix); err != nil {
		return fmt.Errorf("memory: invalid KeyRing: %w", err)
	}
	if callerPub := strings.ToLower(strings.TrimSpace(authenticatedCallerPub)); callerPub != "" {
		holderPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
		if holderPub == "" || !strings.EqualFold(holderPub, callerPub) {
			return fmt.Errorf("%w (caller=%s, credential=%s)", ErrHolderMismatch, callerPub, holderPub)
		}
	}
	if !s.IsKeyValidAt(kr.IssuerPubHex, kr.Scope.IssuedAt) {
		return fmt.Errorf("%w: issuer %s", ErrCredentialRevoked, kr.IssuerPubHex)
	}
	if holder := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex)); holder != "" && !strings.EqualFold(holder, kr.IssuerPubHex) {
		if !s.IsKeyValidAt(holder, nowUnix) {
			return fmt.Errorf("%w: holder %s", ErrCredentialRevoked, holder)
		}
	}
	if cr := strings.ToLower(strings.TrimSpace(kr.ClearanceRoot)); cr != "" {
		if !s.IsKeyValidAt("clearance:"+cr, nowUnix) {
			return fmt.Errorf("%w: clearance %s", ErrCredentialRevoked, cr)
		}
	}
	return nil
}

func (s *Service) resolveAdjudicationKeyRing(ctx context.Context, shard string, in AdjudicateInput) (*lattice.KeyRing, string, error) {
	if in.RequireExplicitKeyRing {
		if in.KeyRing == nil {
			if in.MaxTier != nil {
				return nil, "", fmt.Errorf("%w (maxTier shortcut is restricted to local operator sessions)", ErrCredentialRequired)
			}
			return nil, "", ErrCredentialRequired
		}
		signPub, err := s.port.SigningPubKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
		}
		issuerPubHex := hex.EncodeToString(signPub.Compressed())
		if callerPub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex)); callerPub != "" {
			holderPub := strings.ToLower(strings.TrimSpace(in.KeyRing.Scope.PrincipalPubHex))
			if holderPub == "" || !strings.EqualFold(holderPub, callerPub) {
				return nil, "", fmt.Errorf("%w (caller=%s, credential=%s)", ErrHolderMismatch, callerPub, holderPub)
			}
		}
		return in.KeyRing, issuerPubHex, nil
	}
	if in.KeyRing != nil {
		signPub, err := s.port.SigningPubKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
		}
		return in.KeyRing, hex.EncodeToString(signPub.Compressed()), nil
	}
	if passID := strings.TrimSpace(in.SimulatePassID); passID != "" {
		signPub, err := s.port.SigningPubKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
		}
		simKR, simErr := s.DerivePreviewKeyRingForPass(ctx, shard, passID)
		if simErr != nil {
			return nil, "", simErr
		}
		return simKR, hex.EncodeToString(signPub.Compressed()), nil
	}
	return s.getOrIssueOwnerKeyRing(ctx, shard, in.MaxTier)
}

func (s *Service) resolveAdjudicationAnchorWindow(shard string, atAnchor *int64) (int64, int64, string, error) {
	if atAnchor == nil || *atAnchor < 0 {
		return -1, 0, "", nil
	}
	anc, err := s.db.GetAnchor(shard, *atAnchor)
	if err != nil {
		return 0, 0, "", fmt.Errorf("memory: historical anchor %s#%d not found: %w", shard, *atAnchor, err)
	}
	var pinnedSMT string
	if len(anc.BatchMetaJSON) > 0 {
		var meta store.BatchAnchorMeta
		if json.Unmarshal(anc.BatchMetaJSON, &meta) == nil {
			pinnedSMT = meta.RevocationSMTRoot
		}
	}
	recs, err := s.db.ListFragments(shard)
	if err != nil {
		return 0, 0, "", err
	}
	var maxSeq int64
	for _, r := range recs {
		if r.BatchN >= 0 && r.BatchN <= anc.N && r.Seq > maxSeq {
			maxSeq = r.Seq
		}
	}
	return anc.N, maxSeq, pinnedSMT, nil
}

type cachedConsensusClock struct {
	tsMS   int64
	height int64
	hdrHex string
}

// resolveAdjudicationConsensusClock derives Paper §12 consensus_time / consensus_height strictly from
// SPV-settled BSV block headers (`HeaderTimeUnix * 1000`, enforcing `MedianTimePast * 1000` as a monotonic floor)
// when anchored batches exist, falling back to explicitMS only for unanchored draft evaluations.
func (s *Service) resolveAdjudicationConsensusClock(shard string, atAnchor int64, explicitMS int64) adjConsensusClock {
	var tsMS, height int64
	var hdrHex string
	haveBase := false
	if atAnchor < 0 && s != nil {
		s.clockCacheMu.RLock()
		if cached, ok := s.clockCache[shard]; ok {
			tsMS = cached.tsMS
			height = cached.height
			hdrHex = cached.hdrHex
			haveBase = true
		}
		s.clockCacheMu.RUnlock()
	}
	if !haveBase && s != nil && s.db != nil {
		if anchors, err := s.db.ListAnchors(shard); err == nil && len(anchors) > 0 {
			var mtpFloorSec int64
			for _, a := range anchors {
				if atAnchor >= 0 && a.N > atAnchor {
					break
				}
				if a.BlockHeight > 0 {
					height = a.BlockHeight
				}
				if len(a.BatchMetaJSON) > 0 {
					var meta store.BatchAnchorMeta
					if json.Unmarshal(a.BatchMetaJSON, &meta) == nil {
						if meta.MedianTimePast > mtpFloorSec {
							mtpFloorSec = meta.MedianTimePast
						}
						if meta.HeaderTimeUnix > 0 {
							sec := max(meta.HeaderTimeUnix, mtpFloorSec)
							tsMS = sec * 1000
							if meta.BlockHeaderHex != "" && sec == meta.HeaderTimeUnix {
								hdrHex = meta.BlockHeaderHex
							} else {
								hdrHex = ""
							}
						}
					}
				}
				if tsMS <= 0 && a.CreatedAt > 0 {
					tsMS = a.CreatedAt * 1000
				}
			}
		}
		if atAnchor < 0 {
			s.clockCacheMu.Lock()
			if s.clockCache == nil {
				s.clockCache = make(map[string]cachedConsensusClock, 16)
			}
			if len(s.clockCache) >= 128 {
				clear(s.clockCache)
			}
			s.clockCache[shard] = cachedConsensusClock{tsMS: tsMS, height: height, hdrHex: hdrHex}
			s.clockCacheMu.Unlock()
		}
	}
	if explicitMS > 0 && hdrHex == "" {
		tsMS = explicitMS
	}
	var out []string
	if tsMS > 0 {
		out = append(out, fmt.Sprintf("consensus_clock_ms(%d)", tsMS))
	}
	if height > 0 {
		out = append(out, fmt.Sprintf("consensus_tip_height(%d)", height))
	}
	return adjConsensusClock{
		timeMS:    tsMS,
		height:    height,
		headerHex: hdrHex,
		facts:     out,
	}
}

func principalFromKeyRing(kr *lattice.KeyRing, shard string) policy.Principal {
	maxTier := int64(0)
	id := "keyring-principal"
	if kr != nil {
		if kr.Scope.PrincipalPubHex != "" {
			id = kr.Scope.PrincipalPubHex
		}
		for _, g := range kr.Scope.Grants {
			if g.Shard != shard {
				continue
			}
			for _, t := range g.AllowedTiers {
				if int64(t) > maxTier {
					maxTier = int64(t)
				}
			}
		}
	}
	return policy.Principal{
		Type:  "Agent",
		ID:    id,
		Level: maxTier,
	}
}

func (s *Service) evaluateAdjudicationPolicy(
	in AdjudicateInput,
	shard string,
	kr *lattice.KeyRing,
) (princ policy.Principal, action string, res policy.Resource, denied bool, proof *policy.PolicyDAGProof, polRoot string, err error) {
	if in.PolicyPrincipal != nil {
		princ = *in.PolicyPrincipal
	} else {
		princ = principalFromKeyRing(kr, shard)
	}
	action = strings.TrimSpace(in.PolicyAction)
	if in.PolicyResource != nil {
		res = *in.PolicyResource
	} else {
		res = policy.Resource{
			Type:  "Fragment",
			ID:    shard,
			Level: 0,
			Shard: shard,
			Class: "lawbook",
		}
	}
	dag := s.PolicyDAG()
	if dag == nil {
		if action == "" {
			action = "read"
		}
		return princ, action, res, false, nil, strings.Repeat("0", 64), nil
	}
	polRoot = dag.RootHex()
	explicitGate := action != "" || in.PolicyPrincipal != nil || in.PolicyResource != nil
	if action == "" {
		action = "read"
	}
	if !explicitGate && !dag.HasActionRule(action) {
		return princ, action, res, false, nil, polRoot, nil
	}
	pProof, allowed, err := dag.EvaluateAndProveWithContext(princ, action, res, in.ContextAttrs)
	if err != nil {
		return princ, action, res, false, nil, polRoot, err
	}
	return princ, action, res, !allowed, pProof, polRoot, nil
}

func (s *Service) checkCitedFragmentsPolicyDeniedWithSnapshot(
	shard string,
	snap *CompiledShardSnapshot,
	step *reasoning.DerivationStep,
	princ policy.Principal,
	ctxAttrs map[string]string,
) bool {
	dag := s.PolicyDAG()
	if dag == nil || step == nil || !dag.HasActionRule("read") {
		return false
	}
	for _, ref := range collectCitedFactRefsFromStep(step) {
		if ref.Seq <= 0 {
			continue
		}
		var res policy.Resource
		if snap != nil && ref.Shard == snap.Shard {
			tier, ok := snap.FactTierBySeq[ref.Seq]
			if !ok {
				continue
			}
			res = policy.Resource{
				Type:  "Fragment",
				ID:    fmt.Sprintf("%s#%d", ref.Shard, ref.Seq),
				Level: int64(tier),
				Shard: ref.Shard,
				Class: ClassLawBookFact,
			}
		} else {
			rec, err := s.db.GetFragment(ref.Shard, ref.Seq)
			if err != nil {
				continue
			}
			res = policy.Resource{
				Type:  "Fragment",
				ID:    fmt.Sprintf("%s#%d", ref.Shard, ref.Seq),
				Level: int64(rec.Level),
				Shard: rec.Shard,
				Class: rec.Class,
			}
		}
		if _, allowed, pErr := dag.EvaluateAndProveWithContext(princ, "read", res, ctxAttrs); pErr == nil && !allowed {
			return true
		}
	}
	_ = shard
	return false
}

func computeAdjudicationDerivedTierWithSnapshot(
	snap *CompiledShardSnapshot,
	factRecs []SealedLawBookRecord,
	ruleRecs []SealedLawBookRecord,
	step *reasoning.DerivationStep,
) int {
	if step == nil {
		return 0
	}
	var factTierBySeq, ruleTierBySeq map[int64]int
	if snap != nil && snap.FactTierBySeq != nil && snap.RuleTierBySeq != nil {
		factTierBySeq = snap.FactTierBySeq
		ruleTierBySeq = snap.RuleTierBySeq
	} else {
		factTierBySeq = make(map[int64]int, len(factRecs))
		for _, r := range factRecs {
			factTierBySeq[r.Seq] = r.Tier
		}
		ruleTierBySeq = make(map[int64]int, len(ruleRecs))
		for _, r := range ruleRecs {
			ruleTierBySeq[r.Seq] = r.Tier
		}
	}
	maxTier := 0
	var walk func(st *reasoning.DerivationStep)
	walk = func(st *reasoning.DerivationStep) {
		if st == nil {
			return
		}
		if st.RuleRef != nil && st.RuleRef.Seq > 0 {
			if t := ruleTierBySeq[st.RuleRef.Seq]; t > maxTier {
				maxTier = t
			}
		}
		if st.Aggregation != nil {
			for _, row := range st.Aggregation.SortedBodyRows {
				for i := range row.Premises {
					rp := &row.Premises[i]
					if rp.FactRef != nil && rp.FactRef.Seq > 0 {
						if t := factTierBySeq[rp.FactRef.Seq]; t > maxTier {
							maxTier = t
						}
					}
					if rp.Step != nil {
						walk(rp.Step)
					}
				}
			}
		}
		for i := range st.Premises {
			p := &st.Premises[i]
			if p.FactRef != nil && p.FactRef.Seq > 0 {
				if t := factTierBySeq[p.FactRef.Seq]; t > maxTier {
					maxTier = t
				}
			}
			if p.Step != nil {
				walk(p.Step)
			}
		}
	}
	walk(step)
	return maxTier
}

func (s *Service) buildAdjudicationCausalityTrailWithSnapshot(
	shard string,
	snap *CompiledShardSnapshot,
	step *reasoning.DerivationStep,
	delegations []reasoning.Delegation,
	tr core.AdjudicationTransition,
) []string {
	var trail []string
	for _, d := range delegations {
		trail = append(trail, fmt.Sprintf("delegation:%s:%s", d.Delegator, d.Decision))
	}
	if step != nil {
		for _, ref := range collectCitedFactRefsFromStep(step) {
			if ref.Seq <= 0 {
				continue
			}
			var edges []core.RefinementEdge
			if snap != nil && ref.Shard == snap.Shard && snap.RefinesBySeq != nil {
				edges = snap.RefinesBySeq[ref.Seq]
			} else {
				edges = s.loadFragmentRefines(ref.Shard, ref.Seq)
			}
			for _, e := range edges {
				tSh := e.TargetShard
				if tSh == "" {
					tSh = ref.Shard
				}
				trail = append(trail, fmt.Sprintf("refines:%s#%d->%s#%d(%s)", ref.Shard, ref.Seq, tSh, e.TargetSeq, e.Kind))
			}
			trail = append(trail, fmt.Sprintf("premise:%s#%d", ref.Shard, ref.Seq))
		}
	}
	trail = append(trail, fmt.Sprintf("transition:%s#%d:%s", shard, tr.Seq, tr.PostStateRoot))
	return trail
}

func indexL0ForbidRuleHeads(l0Rules []string) map[string]bool {
	if len(l0Rules) == 0 {
		return nil
	}
	l0Heads := make(map[string]bool)
	for _, ruleSrc := range l0Rules {
		for line := range strings.SplitSeq(ruleSrc, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "%") {
				continue
			}
			head := trimmed
			if cut := strings.Index(head, ":-"); cut >= 0 {
				head = strings.TrimSpace(head[:cut])
			} else {
				head = strings.TrimSuffix(head, ".")
			}
			pIdx := strings.IndexByte(head, '(')
			closeIdx := strings.LastIndexByte(head, ')')
			if pIdx <= 0 || closeIdx <= pIdx {
				continue
			}
			hPred := strings.TrimSpace(head[:pIdx])
			if !strings.HasPrefix(hPred, "forbid") {
				continue
			}
			argsBody := strings.TrimSpace(head[pIdx+1 : closeIdx])
			hArity := 0
			if argsBody != "" {
				hArity = countTopLevelCSVArgs(argsBody)
			}
			l0Heads[fmt.Sprintf("%s/%d", hPred, hArity)] = true
		}
	}
	if len(l0Heads) == 0 {
		return nil
	}
	return l0Heads
}

func autoProhibitionCandidatesFromHeads(qAtom ast.Atom, normQuery string, l0Heads map[string]bool) []string {
	if len(l0Heads) == 0 {
		return nil
	}
	pred := qAtom.Predicate.Symbol
	arity := len(qAtom.Args)
	if pred == "" || strings.HasPrefix(pred, "forbid") {
		return nil
	}
	openIdx := strings.IndexByte(normQuery, '(')
	if openIdx < 0 {
		return nil
	}
	argTail := normQuery[openIdx:]

	candidatePreds := [3]string{"forbid_" + pred, "", "forbid"}
	for _, pfx := range []string{"allow_", "can_", "permit_"} {
		if strings.HasPrefix(pred, pfx) && len(pred) > len(pfx) {
			candidatePreds[1] = "forbid_" + pred[len(pfx):]
			break
		}
	}
	var out []string
	for i, cp := range candidatePreds {
		if cp == "" || (i == 1 && cp == candidatePreds[0]) {
			continue
		}
		if l0Heads[fmt.Sprintf("%s/%d", cp, arity)] {
			out = append(out, cp+argTail)
		}
	}
	return out
}

// autoProhibitionCandidates deterministically derives matching Tier-0 prohibition query atoms
// when a caller omits ProhibitionQueryAtom on Adjudicate. Only rule heads explicitly present at
// Tier 0 (L0 prohibition monotonicity) with exact matching predicate arity are returned.
func autoProhibitionCandidates(queryAtom string, l0Rules []string) []string {
	if len(l0Rules) == 0 {
		return nil
	}
	qAtom, ok := reasoning.ParseGroundFact(queryAtom)
	if !ok {
		return nil
	}
	return autoProhibitionCandidatesFromHeads(qAtom, qAtom.String(), indexL0ForbidRuleHeads(l0Rules))
}

func countTopLevelCSVArgs(s string) int {
	depth := 0
	inQuote := false
	escaped := false
	count := 1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote {
			switch ch {
			case '\\':
				escaped = true
			case '"':
				inQuote = false
			}
			continue
		}
		switch ch {
		case '"':
			inQuote = true
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				count++
			}
		}
	}
	return count
}
