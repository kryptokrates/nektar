package memory

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	cascadeBboxInboxKVKey    = "bbox_cascade_envelopes_v1"
	cascadeBboxReceiptsKVKey = "bbox_cascade_receipts_v1"
	cascadeQuestionMetaKVKey = "cascade_derived_questions_v1"
	maxStoredCascadeNotices  = 64
)

// CascadeNLIVerifier checks whether premise entails hypothesis (returns entailed=false on contradiction/neutral).
type CascadeNLIVerifier func(ctx context.Context, premise, hypothesis string) (entailed bool, contradicted bool, err error)

// CascadeEvent summarizes one cascaded re-derivation or fail-closed review alert triggered by a premise update.
type CascadeEvent struct {
	ID               string `json:"id"`               // 64-hex LightBSV bbox envelope commitment hash
	Box              string `json:"box"`              // "cascade"
	Status           string `json:"status"`           // "updated" | "needs_review"
	PremiseShard     string `json:"premiseShard"`     // source premise Memory
	OldPremiseSeq    int64  `json:"oldPremiseSeq"`    // superseded premise seq
	NewPremiseSeq    int64  `json:"newPremiseSeq,omitempty"`
	OldPremiseHDP    string `json:"oldPremiseHdp,omitempty"`
	NewPremiseHDP    string `json:"newPremiseHdp,omitempty"`
	DerivedShard     string `json:"derivedShard"`     // impacted dependent Memory
	OldDerivedSeq    int64  `json:"oldDerivedSeq"`    // prior derived note seq
	NewDerivedSeq    int64  `json:"newDerivedSeq,omitempty"`
	PrevRev          int    `json:"prevRev,omitempty"`
	NewRev           int    `json:"newRev,omitempty"`
	OldEntity        string `json:"oldEntity,omitempty"`
	NewEntity        string `json:"newEntity,omitempty"`
	Summary          string `json:"summary"`
	Reason           string `json:"reason,omitempty"`
	PremiseStoreRoot string `json:"premiseStoreRoot,omitempty"` // RFC 6962 bcommon/store `premises` root hex
	CommitHash       string `json:"commitHash,omitempty"`
	CreatedAt        int64  `json:"createdAt"`
}

type storedCascadeEnvelope struct {
	ID         string `json:"id"`         // 64-hex SHA-256(envCBOR)
	Office     string `json:"office"`     // normalized BRC-87 bbox office
	EnvCBORB64 string `json:"envCborB64"` // canonical `bbe\x01` CBOR bytes (BRC-78 encrypted)
	CreatedAt  int64  `json:"createdAt"`
}

type storedCascadeReceipts struct {
	ReceiptsB64 []string        `json:"receiptsB64"` // canonical `bbr\x01` boxrec.Receipt CBOR records
	AckedIDs    map[string]bool `json:"ackedIds"`    // verified 64-hex commitments acknowledged by ReceiptsB64
}

// SetCascadeNLIVerifier wires an optional neural NLI verifier (e.g. pure-Go hugot DeBERTa-v3)
// into the AORG cascade re-derivation gate.
func (s *Service) SetCascadeNLIVerifier(fn CascadeNLIVerifier) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.cascadeNLI = fn
	s.mu.Unlock()
}

func (s *Service) getCascadeNLIVerifier() CascadeNLIVerifier {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	fn := s.cascadeNLI
	s.mu.RUnlock()
	return fn
}

// ComputePremiseStoreRoot computes the canonical LightBSV `bcommon/store` (`Name: "premises"`)
// RFC 6962 Merkle root over the target HDP commitments of refines (`Kind == RefinementDerivedFrom`).
func (s *Service) ComputePremiseStoreRoot(defaultShard string, refines []core.RefinementEdge) string {
	if s == nil || s.db == nil {
		return ""
	}
	specs := make([]bstack.PremiseMemberSpec, 0, len(refines))
	for _, e := range refines {
		if e.Kind != core.RefinementDerivedFrom || e.TargetSeq <= 0 {
			continue
		}
		tShard := strings.TrimSpace(e.TargetShard)
		if tShard == "" {
			tShard = defaultShard
		}
		hdpHex := strings.ToLower(strings.TrimSpace(e.TargetHDP))
		var dataLen uint64
		if rec, err := s.db.GetFragment(tShard, e.TargetSeq); err == nil {
			if hdpHex == "" {
				hdpHex = rec.HDP
			}
			dataLen = uint64(max(len(rec.Data), len(rec.Ciphertext)))
		}
		if hdpHex == "" {
			continue
		}
		coord := fmt.Sprintf("%s#%d", tShard, e.TargetSeq)
		if e.TargetClaim != nil && *e.TargetClaim >= 0 {
			coord = fmt.Sprintf("%s#%d#%d", tShard, e.TargetSeq, *e.TargetClaim)
		}
		if sp, pErr := bstack.ParsePremiseMemberHDP(coord, hdpHex, dataLen); pErr == nil {
			specs = append(specs, sp)
		}
	}
	if len(specs) == 0 {
		return ""
	}
	_, ref, err := bstack.BuildPremiseStoreRef(specs)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(ref.Root[:])
}

func (s *Service) saveDerivedQuestionMeta(shard string, seq int64, question string) {
	q := strings.TrimSpace(question)
	if s == nil || s.db == nil || shard == "" || seq <= 0 || q == "" {
		return
	}
	s.cascadeMu.Lock()
	defer s.cascadeMu.Unlock()
	var m map[string]string
	_, _ = s.db.GetJSON(cascadeQuestionMetaKVKey, &m)
	if m == nil {
		m = make(map[string]string)
	}
	m[fmt.Sprintf("%s#%d", shard, seq)] = q
	if len(m) > 512 {
		for k := range m {
			delete(m, k)
			if len(m) <= 384 {
				break
			}
		}
	}
	_ = s.db.SetJSON(cascadeQuestionMetaKVKey, m)
}

func (s *Service) lookupDerivedQuestionMeta(shard string, seq int64) string {
	if s == nil || s.db == nil || shard == "" || seq <= 0 {
		return ""
	}
	s.cascadeMu.Lock()
	defer s.cascadeMu.Unlock()
	var m map[string]string
	if ok, err := s.db.GetJSON(cascadeQuestionMetaKVKey, &m); err == nil && ok {
		return strings.TrimSpace(m[fmt.Sprintf("%s#%d", shard, seq)])
	}
	return ""
}

func (s *Service) recordCascadeBboxAndAudit(ctx context.Context, spec bstack.BboxCascadeNoticeSpec, oldPremiseRoot string, now int64) (CascadeEvent, error) {
	if now <= 0 {
		now = time.Now().Unix()
	}
	ev := CascadeEvent{
		Box:              bstack.BboxCascadeBox,
		Status:           spec.Status,
		PremiseShard:     spec.PremiseShard,
		OldPremiseSeq:    spec.OldPremiseSeq,
		NewPremiseSeq:    spec.NewPremiseSeq,
		OldPremiseHDP:    spec.OldPremiseHDP,
		NewPremiseHDP:    spec.NewPremiseHDP,
		DerivedShard:     spec.DerivedShard,
		OldDerivedSeq:    spec.OldDerivedSeq,
		NewDerivedSeq:    spec.NewDerivedSeq,
		PrevRev:          spec.PrevRev,
		NewRev:           spec.NewRev,
		OldEntity:        spec.OldEntity,
		NewEntity:        spec.NewEntity,
		Summary:          spec.Summary,
		Reason:           spec.Reason,
		PremiseStoreRoot: spec.PremiseStoreRoot,
		CommitHash:       spec.CommitHash,
		CreatedAt:        now,
	}
	if s == nil || s.port == nil || s.db == nil || s.port.WalletInterface() == nil {
		return ev, errors.New("memory: wallet and store required for bbox cascade notice")
	}
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return ev, errors.New("memory: node identity pubkey unavailable")
	}
	office := bstack.NormalizeBboxOffice(bstack.DefaultBboxCascadeOffice)
	created := uint64(max(now, 1))
	expires := created + 14*24*3600

	_, envCBOR, commit32, err := bstack.SealNativeBboxCascadeNotice(
		ctx, s.port.WalletInterface(), office, pubHex, pubHex, spec, created, expires,
	)
	if err != nil {
		return ev, err
	}
	ev.ID = hex.EncodeToString(commit32[:])

	s.cascadeMu.Lock()
	var list []storedCascadeEnvelope
	_, _ = s.db.GetJSON(cascadeBboxInboxKVKey, &list)
	list = append(list, storedCascadeEnvelope{
		ID:         ev.ID,
		Office:     office,
		EnvCBORB64: base64.StdEncoding.EncodeToString(envCBOR),
		CreatedAt:  now,
	})
	if len(list) > maxStoredCascadeNotices {
		list = list[len(list)-maxStoredCascadeNotices:]
	}
	saveErr := s.db.SetJSON(cascadeBboxInboxKVKey, list)
	s.cascadeMu.Unlock()
	if saveErr != nil {
		return ev, saveErr
	}

	// Emit privacy-preserving commitment-only audit line to LightBSV `blogs` (`blb\x01` stream).
	_ = s.EnqueueAuditEvent(ctx, map[string]any{
		"kind":                "aorg_cascade",
		"status":              ev.Status,
		"bboxCommitment":      ev.ID,
		"premiseShard":        ev.PremiseShard,
		"oldPremiseHdp":       ev.OldPremiseHDP,
		"newPremiseHdp":       ev.NewPremiseHDP,
		"derivedShard":        ev.DerivedShard,
		"oldPremiseStoreRoot": oldPremiseRoot,
		"newPremiseStoreRoot": ev.PremiseStoreRoot,
		"commitHash":          ev.CommitHash,
		"timestamp":           now,
	})

	if s.bus != nil {
		kind := "derivation_cascaded"
		if ev.Status != "updated" {
			kind = "derivation_needs_review"
		}
		s.bus.Publish("shard:"+ev.DerivedShard, kind, ev)
	}
	return ev, nil
}

// ListCascadeInbox opens and signature-verifies all unacknowledged LightBSV `bbe\x01`
// `box: "cascade"` envelopes addressed to this node's BRC-100 identity key (newest first).
func (s *Service) ListCascadeInbox(ctx context.Context) ([]CascadeEvent, error) {
	if s == nil || s.db == nil || s.port == nil || s.port.WalletInterface() == nil {
		return nil, nil
	}
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, nil
	}
	s.cascadeMu.Lock()
	var list []storedCascadeEnvelope
	_, _ = s.db.GetJSON(cascadeBboxInboxKVKey, &list)
	var rcps storedCascadeReceipts
	_, _ = s.db.GetJSON(cascadeBboxReceiptsKVKey, &rcps)
	s.cascadeMu.Unlock()

	if len(list) == 0 {
		return []CascadeEvent{}, nil
	}
	w := s.port.WalletInterface()
	out := make([]CascadeEvent, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		item := list[i]
		idLow := strings.ToLower(strings.TrimSpace(item.ID))
		if idLow == "" || (rcps.AckedIDs != nil && rcps.AckedIDs[idLow]) {
			continue
		}
		envCBOR, dErr := base64.StdEncoding.DecodeString(item.EnvCBORB64)
		if dErr != nil || len(envCBOR) == 0 {
			continue
		}
		spec, env, commit32, oErr := bstack.OpenNativeBboxCascadeNotice(ctx, w, pubHex, envCBOR)
		if oErr != nil {
			continue
		}
		cHex := hex.EncodeToString(commit32[:])
		if rcps.AckedIDs != nil && rcps.AckedIDs[cHex] {
			continue
		}
		createdAt := item.CreatedAt
		if createdAt <= 0 && env != nil {
			createdAt = int64(env.Created)
		}
		out = append(out, CascadeEvent{
			ID:               cHex,
			Box:              bstack.BboxCascadeBox,
			Status:           spec.Status,
			PremiseShard:     spec.PremiseShard,
			OldPremiseSeq:    spec.OldPremiseSeq,
			NewPremiseSeq:    spec.NewPremiseSeq,
			OldPremiseHDP:    spec.OldPremiseHDP,
			NewPremiseHDP:    spec.NewPremiseHDP,
			DerivedShard:     spec.DerivedShard,
			OldDerivedSeq:    spec.OldDerivedSeq,
			NewDerivedSeq:    spec.NewDerivedSeq,
			PrevRev:          spec.PrevRev,
			NewRev:           spec.NewRev,
			OldEntity:        spec.OldEntity,
			NewEntity:        spec.NewEntity,
			Summary:          spec.Summary,
			Reason:           spec.Reason,
			PremiseStoreRoot: spec.PremiseStoreRoot,
			CommitHash:       spec.CommitHash,
			CreatedAt:        createdAt,
		})
	}
	return out, nil
}

// AckCascadeInbox issues and verifies a canonical LightBSV `bbr\x01` `boxrec.Receipt`
// acknowledging the specified 64-hex `bbox` `"cascade"` envelope commitment hashes
// (or all currently stored envelopes when ids is empty and ackAll is true).
func (s *Service) AckCascadeInbox(_ context.Context, ids []string, ackAll bool) (string, int, error) {
	if s == nil || s.db == nil || s.port == nil {
		return "", 0, errors.New("memory: service unavailable")
	}
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return "", 0, errors.New("memory: identity pubkey unavailable")
	}
	office := bstack.NormalizeBboxOffice(bstack.DefaultBboxCascadeOffice)

	s.cascadeMu.Lock()
	defer s.cascadeMu.Unlock()

	var list []storedCascadeEnvelope
	_, _ = s.db.GetJSON(cascadeBboxInboxKVKey, &list)
	var rcps storedCascadeReceipts
	_, _ = s.db.GetJSON(cascadeBboxReceiptsKVKey, &rcps)
	if rcps.AckedIDs == nil {
		rcps.AckedIDs = make(map[string]bool)
	}

	targets := make([]string, 0, len(ids))
	if ackAll {
		for _, item := range list {
			c := strings.ToLower(strings.TrimSpace(item.ID))
			if len(c) == 64 && !rcps.AckedIDs[c] {
				targets = append(targets, c)
			}
		}
	} else {
		for _, raw := range ids {
			c := strings.ToLower(strings.TrimSpace(raw))
			if len(c) == 64 && !slices.Contains(targets, c) {
				targets = append(targets, c)
			}
		}
	}
	if len(targets) == 0 {
		return "", 0, nil
	}
	if len(targets) > 64 {
		targets = targets[:64]
	}

	now := uint64(max(time.Now().Unix(), 1))
	receiptCBOR, err := bstack.EncodeNativeBboxCascadeReceipt(office, pubHex, targets, now)
	if err != nil {
		return "", 0, err
	}
	verifiedAcks, err := bstack.DecodeNativeBboxCascadeReceipt(receiptCBOR, office, pubHex)
	if err != nil {
		return "", 0, err
	}
	for _, a := range verifiedAcks {
		rcps.AckedIDs[a] = true
	}
	rcps.ReceiptsB64 = append(rcps.ReceiptsB64, base64.StdEncoding.EncodeToString(receiptCBOR))
	if len(rcps.ReceiptsB64) > maxStoredCascadeNotices {
		rcps.ReceiptsB64 = rcps.ReceiptsB64[len(rcps.ReceiptsB64)-maxStoredCascadeNotices:]
	}
	// Prune acked IDs no longer in the retained envelope ring so state stays strictly bounded.
	retained := make(map[string]bool, len(list))
	for _, item := range list {
		retained[strings.ToLower(strings.TrimSpace(item.ID))] = true
	}
	for k := range rcps.AckedIDs {
		if !retained[k] {
			delete(rcps.AckedIDs, k)
		}
	}
	if err := s.db.SetJSON(cascadeBboxReceiptsKVKey, rcps); err != nil {
		return "", 0, err
	}
	rcpHash := core.ToHex(core.SHA256(receiptCBOR))
	return rcpHash, len(verifiedAcks), nil
}

// AckCascadeNoticesForDerived acknowledges any pending cascade inbox notices targeting
// derivedShard#derivedSeq (or any ancestor in its Supersedes chain) after an operator/user
// manually edits, restores, supersedes, or retracts that derived note.
func (s *Service) AckCascadeNoticesForDerived(ctx context.Context, derivedShard string, derivedSeq int64) int {
	if s == nil || s.db == nil || strings.TrimSpace(derivedShard) == "" || derivedSeq <= 0 {
		return 0
	}
	inbox, err := s.ListCascadeInbox(ctx)
	if err != nil || len(inbox) == 0 {
		return 0
	}
	matchSeqs := map[int64]bool{derivedSeq: true}
	curShard, curSeq := derivedShard, derivedSeq
	for range 24 {
		rec, gErr := s.db.GetFragment(curShard, curSeq)
		if gErr != nil || rec.Supersedes <= 0 || matchSeqs[rec.Supersedes] {
			break
		}
		matchSeqs[rec.Supersedes] = true
		curSeq = rec.Supersedes
	}
	var ids []string
	for _, ev := range inbox {
		if !strings.EqualFold(strings.TrimSpace(ev.DerivedShard), strings.TrimSpace(derivedShard)) {
			continue
		}
		if matchSeqs[ev.OldDerivedSeq] || matchSeqs[ev.NewDerivedSeq] {
			ids = append(ids, ev.ID)
		}
	}
	if len(ids) == 0 {
		return 0
	}
	_, acked, ackErr := s.AckCascadeInbox(ctx, ids, false)
	if ackErr != nil {
		return 0
	}
	return acked
}

// CarryForwardActiveDerivedEdges returns active RefinementDerivedFrom edges from orig,
// advancing any superseded premise target to its latest active head fragment (and dropping
// forgotten or contradicted premises) so manually edited revisions preserve clean lineage.
func (s *Service) CarryForwardActiveDerivedEdges(defaultShard string, orig store.FragmentRecord) []core.RefinementEdge {
	if s == nil || s.db == nil || len(orig.Provenance) == 0 {
		return nil
	}
	prov, err := core.ParseProvenance(orig.Provenance)
	if err != nil || len(prov.Refines) == 0 {
		return nil
	}
	var out []core.RefinementEdge
	seen := make(map[string]bool, len(prov.Refines))
	for _, e := range prov.Refines {
		if e.Kind != core.RefinementDerivedFrom || e.TargetSeq <= 0 {
			continue
		}
		tShard := strings.TrimSpace(e.TargetShard)
		if tShard == "" {
			tShard = defaultShard
		}
		headShard, headRec, ok := s.resolveActivePremiseHead(tShard, e.TargetSeq)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%s#%d", headShard, headRec.Seq)
		if seen[key] {
			continue
		}
		seen[key] = true
		nextEdge := core.RefinementEdge{
			TargetShard: headShard,
			TargetSeq:   headRec.Seq,
			TargetHDP:   headRec.HDP,
			Kind:        core.RefinementDerivedFrom,
			Reason:      e.Reason,
		}
		if headShard == tShard && headRec.Seq == e.TargetSeq {
			nextEdge.TargetClaim = e.TargetClaim
			nextEdge.TargetClaimHash = e.TargetClaimHash
		}
		out = append(out, nextEdge)
	}
	return out
}

func (s *Service) resolveActivePremiseHead(shard string, seq int64) (string, store.FragmentRecord, bool) {
	curShard, curSeq := shard, seq
	visited := make(map[string]bool, 8)
	for range 24 {
		k := fmt.Sprintf("%s#%d", curShard, curSeq)
		if visited[k] {
			break
		}
		visited[k] = true
		rec, err := s.db.GetFragment(curShard, curSeq)
		if err != nil || rec.Forgotten {
			return "", store.FragmentRecord{}, false
		}
		children, cErr := s.db.ListAORGChildren(curShard, curSeq, rec.HDP)
		if cErr != nil || len(children) == 0 {
			if s.EvaluateFragmentValidity(curShard, curSeq).FragmentInvalid() {
				return "", store.FragmentRecord{}, false
			}
			return curShard, rec, true
		}
		var nextShard string
		var nextSeq int64
		for _, ch := range children {
			if core.RefinementKind(ch.Kind) == core.RefinementSupersedes && ch.ToClaimIdx < 0 && ch.FromSeq > nextSeq {
				if cand, gErr := s.db.GetFragment(ch.FromShard, ch.FromSeq); gErr == nil && !cand.Forgotten {
					nextShard = ch.FromShard
					nextSeq = ch.FromSeq
				}
			}
		}
		if nextSeq > 0 {
			curShard, curSeq = nextShard, nextSeq
			continue
		}
		if s.EvaluateFragmentValidity(curShard, curSeq).FragmentInvalid() {
			return "", store.FragmentRecord{}, false
		}
		return curShard, rec, true
	}
	return "", store.FragmentRecord{}, false
}

func (s *Service) countSupersessionDepth(f store.FragmentRecord) int {
	if s == nil || s.db == nil {
		return 1
	}
	depth := 1
	seen := map[int64]bool{f.Seq: true}
	cur := f
	for depth < 24 && cur.Supersedes > 0 && !seen[cur.Supersedes] {
		prev, err := s.db.GetFragment(cur.Shard, cur.Supersedes)
		if err != nil || prev.Forgotten {
			break
		}
		seen[prev.Seq] = true
		depth++
		cur = prev
	}
	return depth
}
