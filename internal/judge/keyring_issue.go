package judge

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
)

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
	if s == nil || s.lattice == nil {
		return make(map[string]*lattice.Manifest), nil
	}
	var records []store.FragmentRecord
	if s.db != nil {
		records, _ = s.db.ListFragments(shard)
	}
	return s.buildGGMManifestsFromRecords(ctx, shard, records)
}

func (s *Service) buildGGMManifestsFromRecords(ctx context.Context, shard string, records []store.FragmentRecord) (map[string]*lattice.Manifest, error) {
	manifests := make(map[string]*lattice.Manifest)
	if s == nil || s.lattice == nil {
		return manifests, nil
	}
	curEp := s.lattice.CurrentEpoch(shard)
	if curEp == 0 {
		curEp = 1
	}
	epochs := map[uint64]bool{curEp: true}
	for _, r := range records {
		if r.LatticeEpoch > 0 {
			epochs[r.LatticeEpoch] = true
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
		PrincipalPubHex:         pubHex,
		IssuedAt:                time.Now().Unix(),
		AllowOwnerVaultInternal: true,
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
	manifests, err = s.buildGGMManifestsFromRecords(ctx, shard, records)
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
		Class:      strings.TrimSpace(r.Class),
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
