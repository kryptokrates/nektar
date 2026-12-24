package judge

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/protocol"
)

// LawBookRulesShardPrefix isolates per-shard encrypted Horn-clause rule records when stored in SQLite/memrepo.
// Rules for shard S live under class "lawbook_rule" inside shard S (sealed under SchemeGGM at their exact tier)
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
	Class      string                  `json:"class,omitempty"`
	IsRule     bool                    `json:"isRule,omitempty"`
	HDP        string                  `json:"hdp"`
	Provenance []byte                  `json:"provenance,omitempty"`
	Envelope   *lattice.SealedEnvelope `json:"envelope,omitempty"`
	Plaintext  []byte                  `json:"plaintext,omitempty"` // ONLY honoured when Tier==0 && Envelope==nil
}

// KeylessEvalInput carries ONLY encrypted Rules records, manifests, and the caller's signed KeyRing.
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
	ABoxIndex            *abox.ShardABoxIndex      `json:"-"`
	DecryptedFactsByTier map[int][]string          `json:"-"`
	DecryptedRulesByTier map[int][]string          `json:"-"`
	MatchedFactSeqs      []int64                   `json:"matchedFactSeqs,omitempty"`
	MatchedRuleSeqs      []int64                   `json:"matchedRuleSeqs,omitempty"`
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

// EvaluateLawBookWithKeyRing is the PURE KEYLESS Rules evaluation boundary.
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
	if _, okQuery := reasoning.ParseGroundFact(in.QueryAtom); !okQuery {
		return nil, fmt.Errorf("memory: invalid formal query atom %q", in.QueryAtom)
	}
	snap, err := compileKeylessShardSnapshot(in.Shard, in.KeyRing, in.Manifests, in.FactRecords, in.RuleRecords, in.ValidSignerAt)
	if err != nil {
		return nil, err
	}
	out, err := EvaluateCompiledSnapshotSinglePass(snap, in.ExtraPublicFacts, in.QueryAtom, "", false)
	if err != nil {
		return nil, err
	}
	return out.EvalRes, nil
}

func openSealedLawBookRecord(rec SealedLawBookRecord, kr *lattice.KeyRing, manifests map[string]*lattice.Manifest) ([]byte, bool, error) {
	return openSealedLawBookRecordWithSession(rec, nil, kr, manifests, nil)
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

func openSealedLawBookRecordWithSession(
	rec SealedLawBookRecord,
	sess *lattice.KeyRingSession,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	validSignerAt func(signerPubHex string, signedAtUnix int64) bool,
) ([]byte, bool, error) {
	var parsedProv core.Provenance
	var hasProv bool
	if len(rec.Provenance) > 0 && validSignerAt != nil {
		prov, pErr := core.ParseProvenance(rec.Provenance)
		if pErr != nil || !validSignerAt(prov.SignerPub, prov.Time) {
			return nil, false, nil //nolint:nilerr // invalid or untrusted provenance excludes record from keyless view
		}
		parsedProv = prov
		hasProv = true
	}
	var plain []byte
	switch {
	case rec.Envelope != nil:
		var (
			p   []byte
			ok  bool
			err error
		)
		if sess != nil {
			p, ok, err = sess.Open(rec.Envelope)
		} else {
			p, ok, err = lattice.OpenWithKeyRing(rec.Envelope, kr, manifests)
		}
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
	_ = parsedProv
	_ = hasProv
	if rec.HDP != "" {
		hdpBytes, hErr := hex.DecodeString(strings.TrimSpace(rec.HDP))
		if hErr != nil || len(hdpBytes) != 32 || !core.VerifyHDP(plain, rec.Provenance, hdpBytes) {
			return nil, false, fmt.Errorf("memory: HDP verification failed on %s#%d", rec.Shard, rec.Seq)
		}
	}
	return plain, true, nil
}

type unlockedLawBookFacts struct {
	byTier          map[int][]string
	committed       []reasoning.CommittedFact
	entriesByTier   map[int][]abox.ABoxEntry
	seqs            []int64
	assertionsBySeq map[int64][]protocol.CanonicalAssertion
	plainBySeq      map[int64][]byte
	tierBySeq       map[int64]int
	classBySeq      map[int64]string
	refinesBySeq    map[int64][]core.RefinementEdge
}

func unlockLawBookFactsWithSignerGate(
	records []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	validSignerAt func(signerPubHex string, signedAtUnix int64) bool,
) (*unlockedLawBookFacts, error) {
	out := &unlockedLawBookFacts{
		byTier:          make(map[int][]string),
		entriesByTier:   make(map[int][]abox.ABoxEntry),
		assertionsBySeq: make(map[int64][]protocol.CanonicalAssertion),
		plainBySeq:      make(map[int64][]byte, len(records)),
		tierBySeq:       make(map[int64]int, len(records)),
		classBySeq:      make(map[int64]string, len(records)),
		refinesBySeq:    make(map[int64][]core.RefinementEdge),
	}
	sess := lattice.NewKeyRingSession(kr, manifests)
	defer sess.Close()

	for _, rec := range records {
		plain, ok, err := openSealedLawBookRecordWithSession(rec, sess, kr, manifests, validSignerAt)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		atoms, assertions := extractStrictGroundAtomsAndAssertions(plain)
		if len(atoms) == 0 {
			continue
		}
		out.seqs = append(out.seqs, rec.Seq)
		out.plainBySeq[rec.Seq] = plain
		out.tierBySeq[rec.Seq] = rec.Tier
		if cls := strings.TrimSpace(rec.Class); cls != "" {
			out.classBySeq[rec.Seq] = cls
		}
		if len(assertions) > 0 {
			out.assertionsBySeq[rec.Seq] = assertions
		}
		if len(rec.Provenance) > 0 {
			if prov, pErr := core.ParseProvenance(rec.Provenance); pErr == nil && len(prov.Refines) > 0 {
				out.refinesBySeq[rec.Seq] = prov.Refines
			}
		}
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
	seenByTier := make(map[int]map[string]struct{})
	var committed []reasoning.CommittedRule
	var seqs []int64
	sess := lattice.NewKeyRingSession(kr, manifests)
	defer sess.Close()

	for _, rec := range records {
		plain, ok, err := openSealedLawBookRecordWithSession(rec, sess, kr, manifests, validSignerAt)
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
		tierSeen := seenByTier[rec.Tier]
		if tierSeen == nil {
			tierSeen = make(map[string]struct{}, len(clauses))
			seenByTier[rec.Tier] = tierSeen
		}
		addedAny := false
		for _, cl := range clauses {
			rh := reasoning.ComputeRuleHash(cl)
			if _, dup := tierSeen[rh]; dup {
				continue
			}
			tierSeen[rh] = struct{}{}
			addedAny = true
			rulesByTier[rec.Tier] = append(rulesByTier[rec.Tier], cl)
			ref := reasoning.FragmentRef{Shard: rec.Shard, Seq: rec.Seq}
			committed = append(committed, reasoning.CommittedRule{
				RuleText: cl,
				Ref:      &ref,
				RuleHash: rh,
				Level:    rec.Tier,
			})
		}
		if addedAny {
			seqs = append(seqs, rec.Seq)
		}
	}
	return rulesByTier, committed, seqs, nil
}

func extractJSONGroundAtomsAndAssertions(plain []byte) ([]string, []protocol.CanonicalAssertion) {
	var env struct {
		Atoms      []string                      `json:"atoms"`
		Assertion  *protocol.CanonicalAssertion  `json:"assertion"`
		Assertions []protocol.CanonicalAssertion `json:"assertions"`
	}
	if err := json.Unmarshal(plain, &env); err != nil {
		return nil, nil
	}
	var out []string
	var normAss []protocol.CanonicalAssertion
	for _, a := range env.Atoms {
		if parsed, ok := reasoning.ParseGroundFact(a); ok {
			out = append(out, parsed.String())
		}
	}
	if env.Assertion != nil {
		na := protocol.NormalizeAssertion(*env.Assertion)
		normAss = append(normAss, na)
		for _, a := range assertionToMangleFacts(*env.Assertion) {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	for _, ass := range env.Assertions {
		na := protocol.NormalizeAssertion(ass)
		normAss = append(normAss, na)
		for _, a := range assertionToMangleFacts(ass) {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	return out, normAss
}

func extractStrictGroundAtomsAndAssertions(plain []byte) ([]string, []protocol.CanonicalAssertion) {
	trimmed := strings.TrimSpace(string(plain))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if out, ass := extractJSONGroundAtomsAndAssertions(plain); len(out) > 0 {
			return out, ass
		}
	}
	var out []string
	var allAss []protocol.CanonicalAssertion
	for line := range strings.SplitSeq(trimmed, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "%") {
			continue
		}
		if strings.HasPrefix(s, "{") {
			if parsed, ass := extractJSONGroundAtomsAndAssertions([]byte(s)); len(parsed) > 0 {
				out = append(out, parsed...)
				allAss = append(allAss, ass...)
				continue
			}
		}
		if parsed, ok := reasoning.ParseGroundFact(s); ok {
			out = append(out, parsed.String())
		}
	}
	return out, allAss
}

// extractStrictGroundAtomsFromPayload parses strict ground Mangle facts from either JSON Rules
// envelope (`{"atoms":[...]}` / `{"assertion":...}`) or line-delimited `.mg` ground facts.
// Free-form prose or non-ground rules inside fact records are rejected/ignored cleanly.
func extractStrictGroundAtomsFromPayload(plain []byte) []string {
	atoms, _ := extractStrictGroundAtomsAndAssertions(plain)
	return atoms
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

// buildABoxEntryForAtom delegates to canonical verifycore.BuildABoxEntryFromGroundAtom.
func buildABoxEntryForAtom(tier int, atomStr, factHDP string) abox.ABoxEntry {
	return verifycore.BuildABoxEntryFromGroundAtom(tier, atomStr, factHDP)
}

func unquoteMangleStr(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

// assertionToMangleFacts materializes a core.CanonicalAssertion into strict typed ground Mangle atoms
// (assertion/9, <predicate>/2, and assertion_qualifier/3).
func assertionToMangleFacts(a protocol.CanonicalAssertion) []string {
	return a.ToMangleAtoms()
}
