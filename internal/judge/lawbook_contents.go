package judge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

// LawBookFactItem represents one unlocked fact record for UI/operator display.
type LawBookFactItem struct {
	Seq        int64                         `json:"seq"`
	Tier       int                           `json:"tier"`
	Domain     string                        `json:"domain"`
	Epoch      uint64                        `json:"epoch"`
	HDP        string                        `json:"hdp"`
	Atoms      []string                      `json:"atoms,omitempty"`
	Assertions []protocol.CanonicalAssertion `json:"assertions,omitempty"`
	Annotation string                        `json:"annotation,omitempty"`
}

// LawBookRuleItem represents one unlocked rule record for UI/operator display.
type LawBookRuleItem struct {
	Seq       int64                    `json:"seq"`
	Tier      int                      `json:"tier"`
	Domain    string                   `json:"domain"`
	Epoch     uint64                   `json:"epoch"`
	HDP       string                   `json:"hdp"`
	Clauses   []string                 `json:"clauses"`
	Explained []render.RuleExplanation `json:"explained,omitempty"`
}

// PredicateSchemaItem represents one parsed predicate_schema(Pred, SubjType, ObjType) constraint.
type PredicateSchemaItem struct {
	Predicate   string `json:"predicate"`
	SubjectType string `json:"subjectType"`
	ObjectType  string `json:"objectType"`
}

// LawBookAnchorItem exposes historical BSV anchor checkpoints for time-travel adjudication replay.
type LawBookAnchorItem struct {
	N           int64  `json:"n"`
	Size        int    `json:"size"`
	RootHex     string `json:"rootHex"`
	TxID        string `json:"txid,omitempty"`
	Settled     bool   `json:"settled"`
	BlockHeight int64  `json:"blockHeight,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
}

// LawBookContents aggregates unlocked facts, rules, policies, schemas, domains, anchors, and signer handle
// strictly via the owner's GGM KeyRing boundary (zero raw private key exposure).
type LawBookContents struct {
	Summary              LawBookStateSummary      `json:"summary"`
	Facts                []LawBookFactItem        `json:"facts"`
	Rules                []LawBookRuleItem        `json:"rules"`
	PolicyRules          []string                 `json:"policyRules"`
	ExplainedPolicyRules []render.RuleExplanation `json:"explainedPolicyRules,omitempty"`
	Schemas              []PredicateSchemaItem    `json:"schemas"`
	Domains              []lattice.DomainEdge     `json:"domains"`
	Anchors              []LawBookAnchorItem      `json:"anchors"`
	SignerHandle         string                   `json:"signerHandle,omitempty"`
}

// LawBookImportResult summarizes a verified, fail-closed `nektar-lawbook/json` Rules import.
type LawBookImportResult struct {
	OK             bool   `json:"ok"`
	Shard          string `json:"shard"`
	ImportedFacts  int    `json:"importedFacts"`
	ImportedRules  int    `json:"importedRules"`
	ImportedPolicy int    `json:"importedPolicy"`
	IssuerHandle   string `json:"issuerHandle,omitempty"`
	IssuerPubHex   string `json:"issuerPubHex,omitempty"`
	ABoxRoot       string `json:"aboxRoot"`
	RulesRoot      string `json:"rulesRoot"`
}

// AccessPassRecord stores non-custodial public metadata of an owner-issued GGM KeyRing
// in local SQLite KV so the console can audit active mandates, simulate restricted checks
// on demand as operator, and 1-click revoke. Under Verification Without Custody, it stores
// ZERO private keys and ZERO secret GGM decryption seeds (`TierEpochSeeds` / `DomainEpochSeeds`).
type AccessPassRecord struct {
	ID                string           `json:"id"`
	Label             string           `json:"label"`
	Harness           string           `json:"harness,omitempty"`
	Shard             string           `json:"shard"`
	RecipientHandle   string           `json:"recipientHandle,omitempty"`
	RecipientPubHex   string           `json:"recipientPubHex,omitempty"`
	Tiers             []int            `json:"tiers"`
	Domains           []string         `json:"domains"`
	MinEpoch          uint64           `json:"minEpoch"`
	MaxEpoch          uint64           `json:"maxEpoch"`
	ClearanceRoot     string           `json:"clearanceRoot"`
	IssuedAt          int64            `json:"issuedAt"`
	ExpiresAtUnix     int64            `json:"expiresAtUnix,omitempty"`
	Status            string           `json:"status"` // "active" | "revoked"
	RevokedAt         int64            `json:"revokedAt,omitempty"`
	SealedEnvelopeHex string           `json:"sealedEnvelopeHex,omitempty"`
	KeyRing           *lattice.KeyRing `json:"keyRing,omitempty"` // omitted at rest ("Verification Without Custody")
}

const (
	kindAccessPass        = "access-pass"
	kindAccessPassRevoked = "access-pass-revoked"
)

// GetLawBookContents decrypts and lists all facts, typed assertions, rules, schemas, policies,
// domain edges, and BSV anchors for `shard` using an explicit owner GGM KeyRing.
func (s *Service) GetLawBookContents(ctx context.Context, shard string) (*LawBookContents, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return nil, err
	}
	summary, err := s.GetLawBookState(sh)
	if err != nil {
		return nil, err
	}
	curEpoch := uint64(1)
	if s.lattice != nil {
		if ep := s.lattice.CurrentEpoch(sh); ep > 0 {
			curEpoch = ep
		}
	}
	kr, err := s.IssueOwnerKeyRing(ctx, sh, 1, curEpoch, nil, nil)
	if err != nil {
		return nil, err
	}
	factRecs, ruleRecs, manifests, err := s.LoadEncryptedLawBookRecords(ctx, sh, 0)
	if err != nil {
		return nil, err
	}

	facts, schemas := s.decodeLawBookFactItems(factRecs, kr, manifests)
	rules := s.decodeLawBookRuleItems(ruleRecs, kr, manifests)

	policyRules := []string{}
	if dag := s.PolicyDAG(); dag != nil {
		if r := dag.Rules(); len(r) > 0 {
			policyRules = append(policyRules, r...)
		}
	}

	domains := s.DomainHierarchy(sh)
	if domains == nil {
		domains = []lattice.DomainEdge{}
	}

	anchors := []LawBookAnchorItem{}
	if rawAnchors, aErr := s.db.ListAnchors(sh); aErr == nil {
		for _, a := range rawAnchors {
			anchors = append(anchors, LawBookAnchorItem{
				N:           a.N,
				Size:        a.Size,
				RootHex:     a.RootHex,
				TxID:        a.TxID,
				Settled:     a.Settled,
				BlockHeight: a.BlockHeight,
				CreatedAt:   a.CreatedAt,
			})
		}
	}

	signerHandle := ""
	if fp := s.SignerFingerProof(); fp != nil {
		signerHandle = fp.Handle
	}

	return &LawBookContents{
		Summary:              *summary,
		Facts:                facts,
		Rules:                rules,
		PolicyRules:          policyRules,
		ExplainedPolicyRules: render.ExplainMangleClauses(policyRules, "en"),
		Schemas:              schemas,
		Domains:              domains,
		Anchors:              anchors,
		SignerHandle:         signerHandle,
	}, nil
}

func (s *Service) decodeLawBookFactItems(
	factRecs []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
) ([]LawBookFactItem, []PredicateSchemaItem) {
	facts := make([]LawBookFactItem, 0, len(factRecs))
	schemas := make([]PredicateSchemaItem, 0)
	seenSchema := make(map[string]bool)
	sess := lattice.NewKeyRingSession(kr, manifests)
	defer sess.Close()
	for _, rec := range factRecs {
		plain, ok, oErr := openSealedLawBookRecordWithSession(rec, sess, kr, manifests, s.IsKeyValidAt)
		if oErr != nil || !ok {
			continue
		}
		atoms, assertions, annotation := parseLawBookFactBytes(plain)
		if len(atoms) == 0 && len(assertions) == 0 {
			continue
		}
		facts = append(facts, LawBookFactItem{
			Seq:        rec.Seq,
			Tier:       rec.Tier,
			Domain:     rec.Domain,
			Epoch:      rec.Epoch,
			HDP:        rec.HDP,
			Atoms:      atoms,
			Assertions: assertions,
			Annotation: annotation,
		})
		for _, rawAtom := range atoms {
			if sc, okSc := parsePredicateSchemaItem(rawAtom); okSc {
				k := sc.Predicate + "|" + sc.SubjectType + "|" + sc.ObjectType
				if !seenSchema[k] {
					seenSchema[k] = true
					schemas = append(schemas, sc)
				}
			}
		}
	}
	return facts, schemas
}

func parseLawBookFactBytes(plain []byte) ([]string, []protocol.CanonicalAssertion, string) {
	var payload LawBookFactPayload
	if json.Unmarshal(plain, &payload) == nil && (len(payload.Atoms) > 0 || len(payload.Assertions) > 0 || payload.Annotation != "") {
		return payload.Atoms, payload.Assertions, payload.Annotation
	}
	return extractStrictGroundAtomsFromPayload(plain), nil, ""
}

func (s *Service) decodeLawBookRuleItems(
	ruleRecs []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
) []LawBookRuleItem {
	rules := make([]LawBookRuleItem, 0, len(ruleRecs))
	sess := lattice.NewKeyRingSession(kr, manifests)
	defer sess.Close()
	for _, rec := range ruleRecs {
		plain, ok, oErr := openSealedLawBookRecordWithSession(rec, sess, kr, manifests, s.IsKeyValidAt)
		if oErr != nil || !ok {
			continue
		}
		clauses := splitNonEmptyRuleClauses(string(plain))
		if len(clauses) == 0 {
			continue
		}
		rules = append(rules, LawBookRuleItem{
			Seq:       rec.Seq,
			Tier:      rec.Tier,
			Domain:    rec.Domain,
			Epoch:     rec.Epoch,
			HDP:       rec.HDP,
			Clauses:   clauses,
			Explained: render.ExplainMangleClauses(clauses, "en"),
		})
	}
	return rules
}

func parsePredicateSchemaItem(raw string) (PredicateSchemaItem, bool) {
	atom, ok := reasoning.ParseGroundFact(raw)
	if !ok || atom.Predicate.Symbol != "predicate_schema" || len(atom.Args) != 3 {
		return PredicateSchemaItem{}, false
	}
	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
			return s[1 : len(s)-1]
		}
		return s
	}
	return PredicateSchemaItem{
		Predicate:   unquote(atom.Args[0].String()),
		SubjectType: unquote(atom.Args[1].String()),
		ObjectType:  unquote(atom.Args[2].String()),
	}, true
}

// ImportLawBookJSON verifies a signed RFC 8259 JSON Rules snapshot fail-closed via `verifycore.VerifyLawBookJSON`
// and commits all verified tier facts and rules into `targetShard`.
func (s *Service) ImportLawBookJSON(ctx context.Context, targetShard string, rawJSON []byte, expectedIssuerPub string) (*LawBookImportResult, error) {
	if len(rawJSON) == 0 {
		return nil, errors.New("memory: empty Rules JSON snapshot")
	}
	ver, err := verifycore.VerifyLawBookJSON(rawJSON, strings.TrimSpace(expectedIssuerPub))
	if err != nil {
		return nil, fmt.Errorf("memory: Rules JSON verification failed: %w", err)
	}
	if !ver.OK {
		reason := ver.Reason
		if reason == "" {
			reason = "invalid Rules snapshot signature or manifest"
		}
		return nil, fmt.Errorf("memory: Rules JSON rejected: %s", reason)
	}
	sh := strings.TrimSpace(targetShard)
	if sh == "" {
		sh = strings.TrimSpace(ver.Manifest.Shard)
	}
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return nil, err
	}

	factTiers := make([]int, 0, len(ver.FactsByTier))
	for tier := range ver.FactsByTier {
		factTiers = append(factTiers, tier)
	}
	sort.Ints(factTiers)
	importedFacts := 0
	for _, tier := range factTiers {
		atoms := ver.FactsByTier[tier]
		if len(atoms) == 0 {
			continue
		}
		if _, err := s.AssertFact(ctx, AssertFactInput{
			Shard:      sh,
			Tier:       tier,
			Domain:     lattice.DefaultDomain,
			Atoms:      atoms,
			Annotation: fmt.Sprintf("Imported from signed Rules %s", ver.Manifest.Shard),
		}); err != nil {
			return nil, fmt.Errorf("memory: import facts (tier %d): %w", tier, err)
		}
		importedFacts += len(atoms)
	}

	ruleTiers := make([]int, 0, len(ver.RulesByTier))
	for tier := range ver.RulesByTier {
		ruleTiers = append(ruleTiers, tier)
	}
	sort.Ints(ruleTiers)
	importedRules := 0
	for _, tier := range ruleTiers {
		clauses := ver.RulesByTier[tier]
		if len(clauses) == 0 {
			continue
		}
		if _, err := s.CommitRules(ctx, CommitRulesInput{
			Shard:  sh,
			Tier:   tier,
			Domain: lattice.DefaultDomain,
			Rules:  clauses,
		}); err != nil {
			return nil, fmt.Errorf("memory: import rules (tier %d): %w", tier, err)
		}
		importedRules += len(clauses)
	}

	// Security invariant (H-17 / Spec 03): never auto-merge policies/policy_dag.mg from an imported
	// JSON snapshot or Hub starter pack into node-global PolicyDAG (which governs every shard and operator ACL).
	importedPolicy := 0

	st, _ := s.GetLawBookState(sh)
	aboxRoot := ""
	rulesRoot := ""
	if st != nil {
		aboxRoot = st.ABoxRoot
		rulesRoot = st.RulesRoot
	}
	return &LawBookImportResult{
		OK:             true,
		Shard:          sh,
		ImportedFacts:  importedFacts,
		ImportedRules:  importedRules,
		ImportedPolicy: importedPolicy,
		IssuerHandle:   ver.Manifest.IssuerHandle,
		IssuerPubHex:   ver.Manifest.IssuerPub,
		ABoxRoot:       aboxRoot,
		RulesRoot:      rulesRoot,
	}, nil
}

// SaveAccessPass appends one issued Access Pass public metadata fragment to __policies__.
// Secret GGM KeyRing seeds are stripped before persistence ("Verification Without Custody").
func (s *Service) SaveAccessPass(rec AccessPassRecord) (*AccessPassRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("memory: database unavailable")
	}
	rec.KeyRing = nil
	if strings.TrimSpace(rec.ID) == "" {
		seed := fmt.Sprintf("%s|%s|%d", rec.Shard, rec.ClearanceRoot, time.Now().UnixNano())
		rec.ID = "pass_" + hex.EncodeToString(core.SHA256([]byte(seed)))[:12]
	}
	if rec.Status == "" {
		rec.Status = "active"
	}
	if rec.IssuedAt == 0 {
		rec.IssuedAt = time.Now().Unix()
	}
	if err := s.appendKeyedStateFrag(context.Background(), PoliciesShard, kindAccessPass, rec.ID, rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *Service) replayAccessPasses(shard string) []AccessPassRecord {
	if s == nil || s.db == nil {
		return nil
	}
	revoked := make(map[string]int64)
	s.replayStateFrags(RevocationsShard, kindAccessPassRevoked, func(key string, payload json.RawMessage) {
		var ts int64
		if json.Unmarshal(payload, &ts) == nil {
			revoked[key] = ts
		}
	})
	sh := strings.TrimSpace(shard)
	var all []AccessPassRecord
	s.replayStateFrags(PoliciesShard, kindAccessPass, func(_ string, payload json.RawMessage) {
		var rec AccessPassRecord
		if json.Unmarshal(payload, &rec) != nil || (sh != "" && rec.Shard != sh) {
			return
		}
		if ts, isRev := revoked[rec.ID]; isRev {
			rec.Status, rec.RevokedAt = "revoked", ts
		}
		rec.KeyRing = nil
		all = append(all, rec)
	})
	if len(all) > 200 {
		all = all[len(all)-200:]
	}
	return all
}

// GetAccessPass returns a saved AccessPassRecord by passID (and optional shard).
func (s *Service) GetAccessPass(shard, passID string) (*AccessPassRecord, bool) {
	pid := strings.TrimSpace(passID)
	if pid == "" {
		return nil, false
	}
	for _, cp := range slices.Backward(s.replayAccessPasses(shard)) {
		if cp.ID == pid {
			return &cp, true
		}
	}
	return nil, false
}

// DerivePreviewKeyRingForPass derives an ephemeral in-memory GGM KeyRing matching a saved
// AccessPassRecord's public scope so an authenticated local operator can simulate what that
// pass can see without the server storing secret GGM seeds at rest.
func (s *Service) DerivePreviewKeyRingForPass(ctx context.Context, shard, passID string) (*lattice.KeyRing, error) {
	pass, ok := s.GetAccessPass(shard, passID)
	if !ok {
		return nil, fmt.Errorf("memory: access pass %q not found", passID)
	}
	if pass.Status == "revoked" {
		return nil, fmt.Errorf("%w: pass %s", ErrCredentialRevoked, pass.ID)
	}
	if pass.ExpiresAtUnix > 0 && time.Now().Unix() > pass.ExpiresAtUnix {
		return nil, fmt.Errorf("%w: pass %s expired", ErrCredentialRevoked, pass.ID)
	}
	return s.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: pass.RecipientPubHex,
		ExpiresAt:       pass.ExpiresAtUnix,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          pass.Shard,
			MinEpoch:       pass.MinEpoch,
			MaxEpoch:       pass.MaxEpoch,
			AllowedTiers:   pass.Tiers,
			AllowedDomains: pass.Domains,
		}},
	})
}

// ListAccessPasses returns saved Access Passes (optionally filtered by shard), newest first,
// guaranteeing secret GGM KeyRing fields are omitted ("Verification Without Custody").
func (s *Service) ListAccessPasses(shard string) ([]AccessPassRecord, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	all := s.replayAccessPasses(shard)
	slices.Reverse(all)
	if all == nil {
		return []AccessPassRecord{}, nil
	}
	return all, nil
}

// MarkAccessPassesRevokedByMember appends revocation fragments in __revocations__ for matching passes.
func (s *Service) MarkAccessPassesRevokedByMember(shard, memberPubHex, passID string) {
	if s == nil || s.db == nil {
		return
	}
	cleanPub := strings.ToLower(strings.TrimSpace(memberPubHex))
	cleanID := strings.TrimSpace(passID)
	now := time.Now().Unix()
	for _, rec := range s.replayAccessPasses(shard) {
		matchID := cleanID != "" && rec.ID == cleanID
		matchPub := cleanPub != "" && strings.EqualFold(rec.RecipientPubHex, cleanPub)
		if (matchID || matchPub) && rec.Status != "revoked" {
			_ = s.appendKeyedStateFrag(context.Background(), RevocationsShard, kindAccessPassRevoked, rec.ID, now)
		}
	}
}
