package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// LawBookRulesShardPrefix isolates per-shard encrypted Horn-clause rule records when stored in SQLite/memrepo.
// Rules for shard S live under class "lawbook_rule" inside shard S (sealed under SchemeV4GGM at their exact tier)
// so each tier's rules share the exact same GGM epoch/domain/tier isolation as its facts.
const (
	ClassLawBookFact = "lawbook_fact"
	ClassLawBookRule = "lawbook_rule"
)

// SealedLawBookRecord is a raw storage record (ciphertext envelope + commitment metadata) passed into
// the pure keyless evaluator EvaluateLawBookWithKeyRing.
type SealedLawBookRecord struct {
	Shard      string                  `json:"shard"`
	Seq        int64                   `json:"seq"`
	Tier       int                     `json:"tier"`
	Domain     string                  `json:"domain"`
	Epoch      uint64                  `json:"epoch"`
	IsRule     bool                    `json:"isRule,omitempty"`
	HDP        string                  `json:"hdp"`
	Provenance []byte                  `json:"provenance,omitempty"`
	Envelope   *lattice.SealedEnvelope `json:"envelope,omitempty"`
	Plaintext  []byte                  `json:"plaintext,omitempty"` // ONLY honoured when Tier==0 && Envelope==nil
}

// KeylessEvalInput carries ONLY encrypted Law Book records, manifests, and the caller's signed KeyRing.
// Crucially, it holds ZERO *Service, ZERO *lattice.Manager, and ZERO wallet/RootProvider references.
type KeylessEvalInput struct {
	Shard                string
	KeyRing              *lattice.KeyRing
	ExpectedIssuerPubHex string
	NowUnix              int64
	ValidSignerAt        func(signerPubHex string, signedAtUnix int64) bool
	Manifests            map[string]*lattice.Manifest
	FactRecords          []SealedLawBookRecord
	RuleRecords          []SealedLawBookRecord
	ExtraPublicFacts     []string // e.g., BSV consensus_time / consensus_height ground atoms
	QueryAtom            string
}

// KeylessEvalResult is the mathematically bounded Datalog evaluation output produced strictly
// from the ground atoms and Horn clauses unlocked by the caller's GGM KeyRing.
type KeylessEvalResult struct {
	Entailed             bool                      `json:"entailed"`
	Proof                *reasoning.DerivationStep `json:"proof,omitempty"`
	DerivationDigest     string                    `json:"derivationDigest,omitempty"`
	ClearanceRoot        string                    `json:"clearanceRoot"`
	UnlockedTiers        []int                     `json:"unlockedTiers"`
	UnlockedFactCount    int                       `json:"unlockedFactCount"`
	UnlockedRuleCount    int                       `json:"unlockedRuleCount"`
	RulesDAG             *reasoning.TieredRulesDAG `json:"-"`
	ABoxIndex            *core.ShardABoxIndex      `json:"-"`
	DecryptedFactsByTier map[int][]string          `json:"-"`
	DecryptedRulesByTier map[int][]string          `json:"-"`
	MatchedFactSeqs      []int64                   `json:"matchedFactSeqs,omitempty"`
	MatchedRuleSeqs      []int64                   `json:"matchedRuleSeqs,omitempty"`
}

// SetDomainHierarchy sets and validates the acyclic domain dominance DAG (Parent -> Child) for shard.
func (s *Service) SetDomainHierarchy(shard string, edges []lattice.DomainEdge) error {
	if s == nil || s.lattice == nil {
		return errors.New("memory: lattice manager unavailable")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return err
	}
	if err := s.lattice.SetDomainHierarchy(sh, edges); err != nil {
		return err
	}
	s.InvalidateOwnerKeyRingCache(sh)
	return nil
}

// DomainHierarchy returns the configured domain dominance edges for shard.
func (s *Service) DomainHierarchy(shard string) []lattice.DomainEdge {
	if s == nil || s.lattice == nil {
		return nil
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	return s.lattice.DomainHierarchy(sh)
}

// SetCounterpartyPub configures the external 2-party BRC-42 ECDH counterparty public key for shard.
func (s *Service) SetCounterpartyPub(shard, counterpartyPubHex string) error {
	if s == nil || s.lattice == nil {
		return errors.New("memory: lattice manager unavailable")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return err
	}
	if err := s.lattice.SetCounterpartyPub(sh, counterpartyPubHex); err != nil {
		return err
	}
	s.InvalidateOwnerKeyRingCache(sh)
	return nil
}

// BuildGGMManifests builds GGM v4 domain-DAG manifests for shard across all active fragment epochs
// (including CurrentEpoch), keyed by both `shard` (current epoch) and `lattice.ManifestEpochKey(shard, ep)`.
func (s *Service) BuildGGMManifests(ctx context.Context, shard string) (map[string]*lattice.Manifest, error) {
	manifests := make(map[string]*lattice.Manifest)
	if s == nil || s.lattice == nil {
		return manifests, nil
	}
	curEp := s.lattice.CurrentEpoch(shard)
	if curEp == 0 {
		curEp = 1
	}
	epochs := map[uint64]bool{curEp: true}
	if records, err := s.db.ListFragments(shard); err == nil {
		for _, r := range records {
			if r.LatticeEpoch > 0 {
				epochs[r.LatticeEpoch] = true
			}
		}
	}
	for ep := range epochs {
		man, err := s.lattice.BuildManifestGGM(ctx, shard, ep)
		if err != nil {
			return nil, err
		}
		if man != nil {
			manifests[lattice.ManifestEpochKey(shard, ep)] = man
			if ep == curEp {
				manifests[shard] = man
			}
		}
	}
	return manifests, nil
}

// RotateLatticeEpoch advances a shard's CLKA/GGM epoch by 1 so subsequent commits seal under
// a fresh epoch branch that older [MinEpoch, MaxEpoch] KeyRings mathematically cannot decrypt.
func (s *Service) RotateLatticeEpoch(shard string) (uint64, error) {
	if s == nil || s.lattice == nil {
		return 0, errors.New("memory: lattice manager unavailable")
	}
	ep, err := s.lattice.RotateEpoch(shard)
	if err != nil {
		return 0, err
	}
	s.InvalidateOwnerKeyRingCache(shard)
	return ep, nil
}

// IssueKeyRing provisions a multi-shard, epoch-interval-bounded GGM binary-HKDF KeyRing
// signed by the node's BSV wallet identity key.
func (s *Service) IssueKeyRing(ctx context.Context, req lattice.KeyRingRequest) (*lattice.KeyRing, error) {
	if s == nil || s.lattice == nil || s.port == nil {
		return nil, errors.New("memory: service lattice or chain port unavailable")
	}
	if req.IssuedAt == 0 {
		req.IssuedAt = time.Now().Unix()
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("memory: resolve signing pubkey for KeyRing: %w", err)
	}
	pubHex := hex.EncodeToString(signPub.Compressed())
	if strings.TrimSpace(req.PrincipalPubHex) == "" {
		req.PrincipalPubHex = pubHex
	}
	if len(req.Grants) > 0 {
		normGrants := make([]lattice.KeyRingGrantRequest, len(req.Grants))
		copy(normGrants, req.Grants)
		for i := range normGrants {
			g := &normGrants[i]
			g.Shard = strings.TrimSpace(g.Shard)
			if g.Shard == "" {
				g.Shard = "default"
			}
			if g.MinEpoch == 0 {
				g.MinEpoch = 1
			}
			if g.MaxEpoch == 0 {
				curEp := s.lattice.CurrentEpoch(g.Shard)
				if curEp == 0 {
					curEp = 1
				}
				if curEp < g.MinEpoch {
					curEp = g.MinEpoch
				}
				g.MaxEpoch = curEp
			}
			if len(g.AllowedTiers) == 0 {
				g.AllowedTiers = []int{0, 25}
			}
			if len(g.AllowedDomains) == 0 {
				g.AllowedDomains = []string{lattice.DefaultDomain}
			} else {
				// Common caller mistake: passing "default" as a domain name when facts live
				// under lattice.DefaultDomain ("general"). Keep "default" AND include "general"
				// so callers using either default alias unlock standard default-domain records
				// without ever dropping literal "default" seals or expanding into custom domains.
				seen := make(map[string]bool, len(g.AllowedDomains)+1)
				rewritten := make([]string, 0, len(g.AllowedDomains)+1)
				for _, d := range g.AllowedDomains {
					clean := strings.TrimSpace(d)
					if clean == "" {
						continue
					}
					if !seen[clean] {
						seen[clean] = true
						rewritten = append(rewritten, clean)
					}
					if clean == "default" && !seen[lattice.DefaultDomain] {
						seen[lattice.DefaultDomain] = true
						rewritten = append(rewritten, lattice.DefaultDomain)
					}
				}
				if len(rewritten) > 0 {
					g.AllowedDomains = rewritten
				}
			}
		}
		req.Grants = normGrants
	}
	signer := func(digest32 []byte) (string, string, error) {
		sig, sErr := s.port.SignDigest(ctx, digest32)
		if sErr != nil {
			return "", "", sErr
		}
		return hex.EncodeToString(sig), pubHex, nil
	}
	kr, err := s.lattice.IssueKeyRing(ctx, req, signer)
	if err != nil {
		return nil, err
	}
	if fp := s.SignerFingerProof(); fp != nil {
		kr.IssuerHandle = fp.Handle
		cp := *fp
		kr.IssuerFingerProof = &cp
	}
	return kr, nil
}

// IssueOwnerKeyRing issues an explicit signed KeyRing for local operator evaluation spanning
// `[minEpoch, maxEpoch]` so even local operator adjudications execute through the exact same
// pure keyless GGM boundary as external principals.
func (s *Service) IssueOwnerKeyRing(
	ctx context.Context,
	shard string,
	minEpoch, maxEpoch uint64,
	tiers []int,
	domains []string,
) (*lattice.KeyRing, error) {
	if maxEpoch == 0 {
		maxEpoch = s.lattice.CurrentEpoch(shard)
		if maxEpoch == 0 {
			maxEpoch = 1
		}
	}
	if minEpoch == 0 {
		minEpoch = 1
	}
	if maxEpoch < minEpoch {
		maxEpoch = minEpoch
	}
	if len(tiers) == 0 {
		tiers = []int{0, 25, 50, 80, 100}
	}
	if len(domains) == 0 {
		domSet := map[string]bool{lattice.DefaultDomain: true}
		if s.lattice != nil {
			for _, d := range s.lattice.ShardDomains(shard) {
				if clean := strings.TrimSpace(d); clean != "" {
					domSet[clean] = true
				}
			}
		}
		if s.db != nil {
			if recs, lErr := s.db.ListFragments(shard); lErr == nil {
				for _, r := range recs {
					if r.Forgotten {
						continue
					}
					if env, ok := unmarshalSealedLatticeEnvelope(r.KeyedMeta); ok && strings.TrimSpace(env.Domain) != "" {
						domSet[strings.TrimSpace(env.Domain)] = true
					}
				}
			}
		}
		domains = make([]string, 0, len(domSet))
		for d := range domSet {
			domains = append(domains, d)
		}
		sort.Strings(domains)
	}
	pubHex := ""
	if s.port != nil {
		if pub, err := s.port.SigningPubKey(ctx); err == nil && pub != nil {
			pubHex = hex.EncodeToString(pub.Compressed())
		}
	}
	return s.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: pubHex,
		IssuedAt:        time.Now().Unix(),
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          shard,
			MinEpoch:       minEpoch,
			MaxEpoch:       maxEpoch,
			AllowedTiers:   tiers,
			AllowedDomains: domains,
		}},
	})
}

// LoadEncryptedLawBookRecords fetches raw encrypted fact and rule records from SQLite for `shard`
// (optionally capped at historical `maxSeq` for deterministic time-travel replay) without decrypting anything!
func (s *Service) LoadEncryptedLawBookRecords(
	ctx context.Context,
	shard string,
	maxSeq int64,
) (facts []SealedLawBookRecord, rules []SealedLawBookRecord, manifests map[string]*lattice.Manifest, err error) {
	records, err := s.db.ListFragments(shard)
	if err != nil {
		return nil, nil, nil, err
	}
	manifests, err = s.BuildGGMManifests(ctx, shard)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, r := range records {
		if r.Forgotten || (maxSeq > 0 && r.Seq > maxSeq) {
			continue
		}
		rec, ok := fragmentRecordToSealedLawBook(r)
		if !ok {
			continue
		}
		if rec.IsRule {
			rules = append(rules, rec)
		} else {
			facts = append(facts, rec)
		}
	}
	return facts, rules, manifests, nil
}

func fragmentRecordToSealedLawBook(r store.FragmentRecord) (SealedLawBookRecord, bool) {
	if strings.EqualFold(strings.TrimSpace(r.RecordClass), string(core.RecordClassTrace)) || strings.EqualFold(strings.TrimSpace(r.Class), ClassAdjudicationCheckpoint) {
		return SealedLawBookRecord{}, false
	}
	rec := SealedLawBookRecord{
		Shard:      r.Shard,
		Seq:        r.Seq,
		Tier:       r.Level,
		Domain:     lattice.DefaultDomain,
		Epoch:      r.LatticeEpoch,
		IsRule:     strings.EqualFold(strings.TrimSpace(r.Class), ClassLawBookRule),
		HDP:        r.HDP,
		Provenance: r.Provenance,
	}
	if env, ok := unmarshalSealedLatticeEnvelope(r.KeyedMeta); ok {
		rec.Envelope = env
		if env.Domain != "" {
			rec.Domain = env.Domain
		}
		if env.Epoch > 0 {
			rec.Epoch = env.Epoch
		}
		return rec, true
	}
	if r.Public && r.Level == 0 && len(r.Ciphertext) > 0 {
		rec.Plaintext = r.Ciphertext
		return rec, true
	}
	return SealedLawBookRecord{}, false
}

func unmarshalSealedLatticeEnvelope(meta []byte) (*lattice.SealedEnvelope, bool) {
	if len(meta) == 0 {
		return nil, false
	}
	var env lattice.SealedEnvelope
	if err := json.Unmarshal(meta, &env); err != nil || env.Scheme == "" {
		return nil, false
	}
	return &env, true
}

func verifyKeyRingRevocationStatus(kr *lattice.KeyRing, nowUnix int64, validSignerAt func(string, int64) bool) error {
	if validSignerAt == nil {
		return nil
	}
	if !validSignerAt(kr.IssuerPubHex, kr.Scope.IssuedAt) {
		return fmt.Errorf("memory: KeyRing issuer %s is revoked or outside §19 key-validity horizon", kr.IssuerPubHex)
	}
	if holder := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex)); holder != "" && !strings.EqualFold(holder, kr.IssuerPubHex) {
		if !validSignerAt(holder, nowUnix) {
			return fmt.Errorf("%w: holder %s", ErrCredentialRevoked, holder)
		}
	}
	if cr := strings.ToLower(strings.TrimSpace(kr.ClearanceRoot)); cr != "" {
		if !validSignerAt("clearance:"+cr, nowUnix) {
			return fmt.Errorf("%w: clearance %s", ErrCredentialRevoked, cr)
		}
	}
	return nil
}

// EvaluateLawBookWithKeyRing is the PURE KEYLESS Robot Judge evaluation boundary.
// It holds ZERO wallet keys, ZERO *lattice.Manager, and ZERO master-key fallbacks.
// Both ground facts AND tier-sealed Horn clauses are unlocked strictly via GGM binary-HKDF
// key derivability from `in.KeyRing`.
func EvaluateLawBookWithKeyRing(in KeylessEvalInput) (*KeylessEvalResult, error) {
	if in.KeyRing == nil {
		return nil, errors.New("memory: keyless evaluation requires a non-nil KeyRing")
	}
	if err := lattice.VerifyKeyRingSignatureAt(in.KeyRing, in.ExpectedIssuerPubHex, in.NowUnix); err != nil {
		return nil, fmt.Errorf("memory: invalid KeyRing: %w", err)
	}
	if err := verifyKeyRingRevocationStatus(in.KeyRing, in.NowUnix, in.ValidSignerAt); err != nil {
		return nil, err
	}
	qAtom, okQuery := reasoning.ParseGroundFact(in.QueryAtom)
	if !okQuery {
		return nil, fmt.Errorf("memory: invalid formal query atom %q", in.QueryAtom)
	}

	uf, err := unlockLawBookFactsWithSignerGate(in.FactRecords, in.KeyRing, in.Manifests, in.ValidSignerAt)
	if err != nil {
		return nil, err
	}
	factsByTier := uf.byTier
	committedFacts := uf.committed
	factEntriesByTier := uf.entriesByTier
	factSeqs := uf.seqs
	for _, pubFact := range in.ExtraPublicFacts {
		clean := strings.TrimSpace(pubFact)
		if clean == "" {
			continue
		}
		parsed, okFact := reasoning.ParseGroundFact(clean)
		if !okFact {
			return nil, fmt.Errorf("memory: invalid extra public fact %q", clean)
		}
		norm := parsed.String()
		factsByTier[0] = append(factsByTier[0], norm)
		factEntriesByTier[0] = append(factEntriesByTier[0], buildABoxEntryForAtom(0, norm, ""))
		committedFacts = append(committedFacts, reasoning.CommittedFact{
			Atom: norm,
			Ref:  reasoning.FragmentRef{Shard: in.Shard, Seq: 0},
		})
	}

	rulesByTier, committedRules, ruleSeqs, err := unlockLawBookRulesWithSignerGate(in.RuleRecords, in.KeyRing, in.Manifests, in.ValidSignerAt)
	if err != nil {
		return nil, err
	}
	var allFactAtoms []string
	for _, list := range factsByTier {
		allFactAtoms = append(allFactAtoms, list...)
	}
	for _, bridgeRule := range reasoning.BuiltinTemporalBridgeRulesForFacts(allFactAtoms) {
		rulesByTier[0] = append(rulesByTier[0], bridgeRule)
		ref := reasoning.FragmentRef{Shard: in.Shard, Seq: 0}
		committedRules = append(committedRules, reasoning.CommittedRule{
			RuleText: bridgeRule,
			Ref:      &ref,
			RuleHash: reasoning.ComputeRuleHash(bridgeRule),
			Level:    0,
		})
	}

	// Build canonical per-tier ABox index and TieredRulesDAG strictly over unlocked tiers.
	aboxIdx, err := core.BuildShardABoxIndex(factEntriesByTier)
	if err != nil {
		return nil, fmt.Errorf("memory: build unlocked ABox index: %w", err)
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(rulesByTier)
	if err != nil {
		return nil, fmt.Errorf("memory: compile unlocked TieredRulesDAG: %w", err)
	}

	// Compute deterministic unlocked tier list and evaluate with canonical mangle-go fixed-point proof engine.
	unlockedTiers := collectUnlockedTiers(factsByTier, rulesByTier)
	step, entailed, err := reasoning.EntailsWithProof(committedFacts, committedRules, qAtom.String())
	if err != nil {
		return nil, fmt.Errorf("memory: formal evaluation error: %w", err)
	}

	derivDigest := strings.Repeat("0", 64)
	if entailed && step != nil {
		d, dErr := reasoning.ComputeDerivationDigest(step)
		if dErr != nil {
			return nil, fmt.Errorf("memory: compute derivation digest: %w", dErr)
		}
		derivDigest = d
	}

	return &KeylessEvalResult{
		Entailed:             entailed,
		Proof:                step,
		DerivationDigest:     derivDigest,
		ClearanceRoot:        in.KeyRing.ClearanceRoot,
		UnlockedTiers:        unlockedTiers,
		UnlockedFactCount:    len(committedFacts),
		UnlockedRuleCount:    len(committedRules),
		RulesDAG:             rulesDAG,
		ABoxIndex:            aboxIdx,
		DecryptedFactsByTier: factsByTier,
		DecryptedRulesByTier: rulesByTier,
		MatchedFactSeqs:      factSeqs,
		MatchedRuleSeqs:      ruleSeqs,
	}, nil
}

func openSealedLawBookRecord(rec SealedLawBookRecord, kr *lattice.KeyRing, manifests map[string]*lattice.Manifest) ([]byte, bool, error) {
	return openSealedLawBookRecordChecked(rec, kr, manifests, nil)
}

// isLegacyForeignCustodyEnvelope handles pre-CounterpartyPub KeyRings (where gr.CounterpartyPub is empty)
// encountering historical records written under an earlier wallet custody key (different SignerPub != kr.IssuerPubHex).
// For all KeyRings carrying CounterpartyPub, lattice.OpenWithKeyRing enforces counterparty scope directly.
func isLegacyForeignCustodyEnvelope(rec SealedLawBookRecord, kr *lattice.KeyRing) bool {
	if rec.Envelope == nil || kr == nil || len(rec.Provenance) == 0 {
		return false
	}
	issuer := strings.TrimSpace(kr.IssuerPubHex)
	if issuer == "" {
		return false
	}
	for i := range kr.Grants {
		gr := &kr.Grants[i]
		if gr.Scope.Shard == rec.Envelope.Shard && strings.TrimSpace(gr.CounterpartyPub) != "" {
			return false
		}
	}
	prov, err := core.ParseProvenance(rec.Provenance)
	if err != nil || strings.TrimSpace(prov.SignerPub) == "" {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(prov.SignerPub), issuer)
}

func openSealedLawBookRecordChecked(
	rec SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	validSignerAt func(signerPubHex string, signedAtUnix int64) bool,
) ([]byte, bool, error) {
	if validSignerAt != nil && len(rec.Provenance) > 0 {
		validSigner := false
		if prov, pErr := core.ParseProvenance(rec.Provenance); pErr == nil && validSignerAt(prov.SignerPub, prov.Time) {
			validSigner = true
		}
		if !validSigner {
			return nil, false, nil
		}
	}
	var plain []byte
	switch {
	case rec.Envelope != nil:
		p, ok, err := lattice.OpenWithKeyRing(rec.Envelope, kr, manifests)
		if err != nil {
			if isLegacyForeignCustodyEnvelope(rec, kr) {
				return nil, false, nil
			}
			return nil, false, err
		}
		if !ok {
			return nil, false, nil
		}
		plain = p
	case rec.Tier == 0 && len(rec.Plaintext) > 0:
		plain = rec.Plaintext
	default:
		return nil, false, nil
	}
	if rec.HDP != "" {
		hdpBytes, hErr := hex.DecodeString(strings.TrimSpace(rec.HDP))
		if hErr != nil || len(hdpBytes) != 32 || !core.VerifyHDP(plain, rec.Provenance, hdpBytes) {
			return nil, false, fmt.Errorf("memory: HDP verification failed on %s#%d", rec.Shard, rec.Seq)
		}
	}
	return plain, true, nil
}

type unlockedLawBookFacts struct {
	byTier        map[int][]string
	committed     []reasoning.CommittedFact
	entriesByTier map[int][]core.ABoxEntry
	seqs          []int64
}

func unlockLawBookFactsWithSignerGate(
	records []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	validSignerAt func(signerPubHex string, signedAtUnix int64) bool,
) (*unlockedLawBookFacts, error) {
	out := &unlockedLawBookFacts{
		byTier:        make(map[int][]string),
		entriesByTier: make(map[int][]core.ABoxEntry),
	}

	for _, rec := range records {
		plain, ok, err := openSealedLawBookRecordChecked(rec, kr, manifests, validSignerAt)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		atoms := extractStrictGroundAtomsFromPayload(plain)
		if len(atoms) == 0 {
			continue
		}
		out.seqs = append(out.seqs, rec.Seq)
		for _, a := range atoms {
			out.byTier[rec.Tier] = append(out.byTier[rec.Tier], a)
			out.entriesByTier[rec.Tier] = append(out.entriesByTier[rec.Tier], buildABoxEntryForAtom(rec.Tier, a, rec.HDP))
			out.committed = append(out.committed, reasoning.CommittedFact{
				Atom: a,
				Ref:  reasoning.FragmentRef{Shard: rec.Shard, Seq: rec.Seq},
				HDP:  rec.HDP,
			})
		}
	}
	return out, nil
}

func unlockLawBookRulesWithSignerGate(
	records []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	validSignerAt func(signerPubHex string, signedAtUnix int64) bool,
) (map[int][]string, []reasoning.CommittedRule, []int64, error) {
	rulesByTier := make(map[int][]string)
	var committed []reasoning.CommittedRule
	var seqs []int64

	for _, rec := range records {
		plain, ok, err := openSealedLawBookRecordChecked(rec, kr, manifests, validSignerAt)
		if err != nil {
			return nil, nil, nil, err
		}
		if !ok {
			continue
		}
		clauses := splitNonEmptyRuleClauses(string(plain))
		if len(clauses) == 0 {
			continue
		}
		seqs = append(seqs, rec.Seq)
		for _, cl := range clauses {
			rulesByTier[rec.Tier] = append(rulesByTier[rec.Tier], cl)
			ref := reasoning.FragmentRef{Shard: rec.Shard, Seq: rec.Seq}
			committed = append(committed, reasoning.CommittedRule{
				RuleText: cl,
				Ref:      &ref,
				RuleHash: reasoning.ComputeRuleHash(cl),
				Level:    rec.Tier,
			})
		}
	}
	return rulesByTier, committed, seqs, nil
}

func extractJSONGroundAtoms(plain []byte) []string {
	var env struct {
		Atoms      []string                  `json:"atoms"`
		Assertion  *core.CanonicalAssertion  `json:"assertion"`
		Assertions []core.CanonicalAssertion `json:"assertions"`
	}
	if err := json.Unmarshal(plain, &env); err != nil {
		return nil
	}
	var out []string
	for _, a := range env.Atoms {
		if parsed, ok := reasoning.ParseGroundFact(a); ok {
			out = append(out, parsed.String())
		}
	}
	if env.Assertion != nil {
		for _, a := range assertionToMangleFacts(*env.Assertion) {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	for _, ass := range env.Assertions {
		for _, a := range assertionToMangleFacts(ass) {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	return out
}

// extractStrictGroundAtomsFromPayload parses strict ground Mangle facts from either a JSON Law Book
// envelope (`{"atoms":[...]}` / `{"assertion":...}`) or line-delimited `.mg` ground facts.
// Free-form prose or non-ground rules inside fact records are rejected/ignored cleanly.
func extractStrictGroundAtomsFromPayload(plain []byte) []string {
	trimmed := strings.TrimSpace(string(plain))
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if out := extractJSONGroundAtoms(plain); len(out) > 0 {
			return out
		}
	}
	var out []string
	for line := range strings.SplitSeq(trimmed, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "%") {
			continue
		}
		if strings.HasPrefix(s, "{") {
			if parsed := extractJSONGroundAtoms([]byte(s)); len(parsed) > 0 {
				out = append(out, parsed...)
				continue
			}
		}
		if parsed, ok := reasoning.ParseGroundFact(s); ok {
			out = append(out, parsed.String())
		}
	}
	return out
}

func splitNonEmptyRuleClauses(raw string) []string {
	var out []string
	for line := range strings.SplitSeq(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "%") {
			continue
		}
		out = append(out, s)
	}
	return out
}

func collectUnlockedTiers(factsByTier, rulesByTier map[int][]string) []int {
	tierSet := make(map[int]struct{})
	for t := range factsByTier {
		tierSet[t] = struct{}{}
	}
	for t := range rulesByTier {
		tierSet[t] = struct{}{}
	}
	tiers := make([]int, 0, len(tierSet))
	for t := range tierSet {
		tiers = append(tiers, t)
	}
	sort.Ints(tiers)
	return tiers
}

// buildABoxEntryForAtom creates a canonical per-tier ABoxEntry for an atom string.
// For monotonic revision predicates (`asserted_fact(Key, Val, Epoch)` and `retracted_key(Key, Epoch)`),
// it encodes the fixed-width 8-byte big-endian OrderKey required for single-adjacent-leaf range proofs.
func buildABoxEntryForAtom(tier int, atomStr, factHDP string) core.ABoxEntry {
	atom, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return core.ABoxEntry{
			Tier:      tier,
			Predicate: "unknown",
			OrderKey:  core.BuildABoxOrderKey("unknown", atomStr),
			Atom:      atomStr,
			FactHDP:   factHDP,
		}
	}
	pred := atom.Predicate.Symbol
	args := make([]string, len(atom.Args))
	for i, a := range atom.Args {
		args[i] = a.String()
	}
	if pred == "asserted_fact" && len(atom.Args) == 3 {
		if ep, okEp := parseUint64Arg(args[2]); okEp {
			return core.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  core.BuildRevisionOrderKey(pred, unquoteMangleStr(args[0]), ep, unquoteMangleStr(args[1])),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	if pred == "retracted_key" && len(atom.Args) == 2 {
		if ep, okEp := parseUint64Arg(args[1]); okEp {
			return core.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  core.BuildRevisionOrderKey(pred, unquoteMangleStr(args[0]), ep, ""),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	return core.ABoxEntry{
		Tier:      tier,
		Predicate: pred,
		OrderKey:  core.BuildABoxOrderKey(pred, args...),
		Atom:      atom.String(),
		FactHDP:   factHDP,
	}
}

func parseUint64Arg(s string) (uint64, bool) {
	var v uint64
	if len(s) == 0 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		v = v*10 + uint64(s[i]-'0')
	}
	return v, true
}

func unquoteMangleStr(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// assertionToMangleFacts materializes a core.CanonicalAssertion into strict typed ground Mangle atoms
// (assertion/9, <predicate>/2, and assertion_qualifier/3).
func assertionToMangleFacts(a core.CanonicalAssertion) []string {
	return a.ToMangleAtoms()
}
