package verifycore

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

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/artifactsig"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

const (
	// LawBookArchiveFormat identifies standard RFC 8259 JSON Rules snapshots.
	LawBookArchiveFormat = "nektar-lawbook/json"

	lawBookTruthNote = "These signed Rules prove the exact committed ground atoms, Horn clauses, and PolicyDAG roots recorded at export time using cryptographic selective disclosure (not zero-knowledge SNARKs). They do not prove external real-world truth."

	maxLawBookJSONBytes = 32 << 20
)

var tagLawBookJSON = []byte("nektar:lawbook-json")

// LawBookILangBinding binds an authored .ilang source file's SHA-256, CompilerVersion, and
// compiled .mg SHA-256 inside the ECDSA-signed JSON Rules manifest.
type LawBookILangBinding struct {
	Path             string `json:"path"`
	SourceSHA256     string `json:"sourceSha256"`
	CompilerVersion  string `json:"compilerVersion"`
	CompiledMGSHA256 string `json:"compiledMgSha256"`
	Source           string `json:"-"`
}

// LawBookArchiveManifest summarizes a standard RFC 8259 JSON Rules snapshot.
type LawBookArchiveManifest struct {
	Format          string                `json:"format"`
	Shard           string                `json:"shard"`
	ExportedAt      int64                 `json:"exportedAt"`
	Tiers           []int                 `json:"tiers"`
	FactCount       int                   `json:"factCount"`
	RuleCount       int                   `json:"ruleCount"`
	PolicyRuleCount int                   `json:"policyRuleCount"`
	ABoxRoot        string                `json:"aboxRoot"`
	RulesRoot       string                `json:"rulesRoot"`
	PolicyRoot      string                `json:"policyRoot,omitempty"`
	ClearanceRoot   string                `json:"clearanceRoot,omitempty"`
	ILangBindings   []LawBookILangBinding `json:"ilangBindings,omitempty"`
	IssuerPub       string                `json:"issuerPub,omitempty"`
	IssuerHandle    string                `json:"issuerHandle,omitempty"`
	TruthNote       string                `json:"truthNote"`
}

// LawBookArchiveProof binds the manifest digest via ECDSA and carries per-tier commitments,
// key-rotation certificates, non-revocation SMT proofs, and optional bfinger handle SPV proof.
type LawBookArchiveProof struct {
	ManifestDigest       string                          `json:"manifestDigest"`
	IssuerPub            string                          `json:"issuerPub,omitempty"`
	IssuerSig            string                          `json:"issuerSig,omitempty"`
	SignerIdentityPub    string                          `json:"signerIdentityPub,omitempty"`
	SignerIdentitySig    string                          `json:"signerIdentitySig,omitempty"`
	FingerProof          *core.BfingerHandleProof        `json:"fingerProof,omitempty"`
	GenesisIssuerPub     string                          `json:"genesisIssuerPub,omitempty"`
	RotationChain        []contracts.RotationCert        `json:"rotationChain,omitempty"`
	RevocationProofs     []AuditRevocationProof          `json:"revocationProofs,omitempty"`
	ABoxTierCommitments  []abox.ABoxTierCommitment       `json:"aboxTierCommitments,omitempty"`
	TierRulesCommitments []reasoning.TierRulesCommitment `json:"tierRulesCommitments,omitempty"`
}

// LawBookDocument is the self-contained standard RFC 8259 JSON representation of a signed Rules snapshot.
type LawBookDocument struct {
	Manifest     LawBookArchiveManifest `json:"manifest"`
	Proof        LawBookArchiveProof    `json:"proof"`
	FactsByTier  map[int][]string       `json:"factsByTier,omitempty"`
	RulesByTier  map[int][]string       `json:"rulesByTier,omitempty"`
	PolicyRules  []string               `json:"policyRules,omitempty"`
	ILangSources map[string]string      `json:"ilangSources,omitempty"`
}

// LawBookJSONInput holds ground Mangle atoms, stratified Horn clauses, and optional PolicyDAG rules.
type LawBookJSONInput struct {
	Shard             string
	ExportedAt        int64
	ClearanceRoot     string
	FactsByTier       map[int][]string
	RulesByTier       map[int][]string
	PolicyRules       []string
	ILangBindings     []LawBookILangBinding
	IssuerPubHex      string
	IssuerHandle      string
	FingerProof       *core.BfingerHandleProof
	SignerIdentityPub string
	SignIdentityBind  func(tag, payload []byte) (string, error)
	GenesisIssuerPub  string
	RotationChain     []contracts.RotationCert
	RevocationProofs  []AuditRevocationProof
	SignDigest        func(digest32 []byte) ([]byte, error)
}

// LawBookJSONVerifyResult reports offline verification of a signed JSON Rules snapshot.
type LawBookJSONVerifyResult struct {
	OK                bool                      `json:"ok"`
	SignatureVerified bool                      `json:"signatureVerified"`
	HandleVerified    bool                      `json:"handleVerified,omitempty"`
	Manifest          LawBookArchiveManifest    `json:"manifest"`
	FactsByTier       map[int][]string          `json:"factsByTier"`
	RulesByTier       map[int][]string          `json:"rulesByTier"`
	PolicyRules       []string                  `json:"policyRules,omitempty"`
	ABoxIndex         *abox.ShardABoxIndex      `json:"-"`
	RulesDAG          *reasoning.TieredRulesDAG `json:"-"`
	Reason            string                    `json:"reason,omitempty"`
	RefusalCode       string                    `json:"refusalCode,omitempty"`
}

// LawBookReplayResult reports independent offline query replay against a signed JSON Rules snapshot.
type LawBookReplayResult struct {
	OK               bool                      `json:"ok"`
	QueryAtom        string                    `json:"queryAtom"`
	Verdict          string                    `json:"verdict"` // "PROVEN" | "DENIED" | "UNPROVABLE"
	Entailed         bool                      `json:"entailed"`
	Proof            *reasoning.DerivationStep `json:"proof,omitempty"`
	DerivationDigest string                    `json:"derivationDigest"`
	Manifest         LawBookArchiveManifest    `json:"manifest"`
}

// ComputeLawBookManifestDigest computes the canonical 32-byte digest of a LawBookArchiveManifest.
func ComputeLawBookManifestDigest(m LawBookArchiveManifest) ([]byte, error) {
	raw, err := core.CanonicalJSON(m)
	if err != nil {
		return nil, err
	}
	return core.DSHA256(core.Concat(tagLawBookJSON, raw)), nil
}

func canonicalizeTierFacts(factsByTier map[int][]string) (map[int][]string, map[int][]abox.ABoxEntry, int, error) {
	norm := make(map[int][]string, len(factsByTier))
	entries := make(map[int][]abox.ABoxEntry, len(factsByTier))
	total := 0
	for tier, raw := range factsByTier {
		var list []string
		for _, f := range raw {
			s := strings.TrimSpace(f)
			if s == "" {
				continue
			}
			atom, ok := reasoning.ParseGroundFact(s)
			if !ok {
				return nil, nil, 0, fmt.Errorf("lawbook_json: tier %d contains non-ground fact %q", tier, s)
			}
			list = append(list, atom.String())
		}
		sort.Strings(list)
		list = slices.Compact(list)
		if len(list) == 0 {
			continue
		}
		norm[tier] = list
		total += len(list)
		for _, a := range list {
			entries[tier] = append(entries[tier], BuildABoxEntryFromGroundAtom(tier, a, ""))
		}
	}
	return norm, entries, total, nil
}

func collectSortedLawBookTiers(factsByTier, rulesByTier map[int][]string) []int {
	seen := make(map[int]struct{})
	for t := range factsByTier {
		seen[t] = struct{}{}
	}
	for t := range rulesByTier {
		seen[t] = struct{}{}
	}
	tiers := make([]int, 0, len(seen))
	for t := range seen {
		tiers = append(tiers, t)
	}
	sort.Ints(tiers)
	return tiers
}

// ExportLawBookJSON builds a deterministic, offline-verifiable RFC 8259 JSON Rules snapshot.
func ExportLawBookJSON(in LawBookJSONInput) ([]byte, *LawBookArchiveManifest, error) {
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		return nil, nil, errors.New("lawbook_json: shard is required")
	}
	normFacts, aboxEntries, factCount, err := canonicalizeTierFacts(in.FactsByTier)
	if err != nil {
		return nil, nil, err
	}
	aboxIdx, err := abox.BuildShardABoxIndex(aboxEntries)
	if err != nil {
		return nil, nil, fmt.Errorf("lawbook_json: build ABoxIndex: %w", err)
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(in.RulesByTier)
	if err != nil {
		return nil, nil, fmt.Errorf("lawbook_json: compile TieredRulesDAG: %w", err)
	}
	var polRoot string
	var polRules []string
	if len(in.PolicyRules) > 0 {
		polDAG, pErr := policy.CompilePolicyDAG(in.PolicyRules)
		if pErr != nil {
			return nil, nil, fmt.Errorf("lawbook_json: compile PolicyDAG: %w", pErr)
		}
		polRoot = polDAG.RootHex()
		polRules = polDAG.Rules()
	}

	ruleCount := 0
	normRules := make(map[int][]string, len(rulesDAG.RulesByTier))
	var tierRuleCommits []reasoning.TierRulesCommitment
	for _, tier := range rulesDAG.TierOrder {
		rList := rulesDAG.RulesByTier[tier]
		if len(rList) == 0 {
			continue
		}
		normRules[tier] = append([]string(nil), rList...)
		ruleCount += len(rList)
		tierRuleCommits = append(tierRuleCommits, reasoning.TierRulesCommitment{
			Tier:        tier,
			RuleCount:   len(rList),
			TierRootHex: core.ToHex(rulesDAG.TierRoots[tier]),
		})
	}
	var aboxTierCommits []abox.ABoxTierCommitment
	for _, tier := range aboxIdx.TierOrder {
		aboxTierCommits = append(aboxTierCommits, aboxIdx.Tiers[tier].Commitment())
	}

	exportedAt := in.ExportedAt
	if exportedAt == 0 {
		exportedAt = time.Now().Unix()
	}
	ilangBindings, ilangSources := collectILangBindingsForExport(in.ILangBindings)

	manifest := LawBookArchiveManifest{
		Format:          LawBookArchiveFormat,
		Shard:           shard,
		ExportedAt:      exportedAt,
		Tiers:           collectSortedLawBookTiers(normFacts, normRules),
		FactCount:       factCount,
		RuleCount:       ruleCount,
		PolicyRuleCount: len(polRules),
		ABoxRoot:        aboxIdx.TopRootHex(),
		RulesRoot:       rulesDAG.RootHex(),
		PolicyRoot:      polRoot,
		ClearanceRoot:   strings.ToLower(strings.TrimSpace(in.ClearanceRoot)),
		ILangBindings:   ilangBindings,
		IssuerPub:       strings.ToLower(strings.TrimSpace(in.IssuerPubHex)),
		IssuerHandle:    strings.TrimSpace(in.IssuerHandle),
		TruthNote:       lawBookTruthNote,
	}
	if manifest.IssuerHandle == "" && in.FingerProof != nil {
		manifest.IssuerHandle = strings.TrimSpace(in.FingerProof.Handle)
	}
	digest, err := ComputeLawBookManifestDigest(manifest)
	if err != nil {
		return nil, nil, err
	}
	proof := LawBookArchiveProof{
		ManifestDigest:       hex.EncodeToString(digest),
		IssuerPub:            manifest.IssuerPub,
		FingerProof:          in.FingerProof,
		GenesisIssuerPub:     strings.ToLower(strings.TrimSpace(in.GenesisIssuerPub)),
		RotationChain:        in.RotationChain,
		RevocationProofs:     in.RevocationProofs,
		ABoxTierCommitments:  aboxTierCommits,
		TierRulesCommitments: tierRuleCommits,
	}
	if in.SignDigest != nil {
		sig, sErr := in.SignDigest(digest)
		if sErr != nil {
			return nil, nil, fmt.Errorf("lawbook_json: sign manifest: %w", sErr)
		}
		proof.IssuerSig = hex.EncodeToString(sig)
	}
	if in.SignIdentityBind != nil && strings.TrimSpace(in.SignerIdentityPub) != "" {
		idPub := strings.ToLower(strings.TrimSpace(in.SignerIdentityPub))
		payload := auditIdentityBindPayload(manifest.IssuerPub, proof.ManifestDigest, manifest.IssuerHandle)
		if idSig, bErr := in.SignIdentityBind(tagAuditIdentityBindV1, payload); bErr == nil && idSig != "" {
			proof.SignerIdentityPub = idPub
			proof.SignerIdentitySig = idSig
		}
	}

	doc := LawBookDocument{
		Manifest:     manifest,
		Proof:        proof,
		FactsByTier:  normFacts,
		RulesByTier:  normRules,
		PolicyRules:  polRules,
		ILangSources: ilangSources,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, nil, fmt.Errorf("lawbook_json: encode document: %w", err)
	}
	return append(raw, '\n'), &manifest, nil
}

// IsLawBookJSON reports whether raw is a standard Nektar JSON Rules snapshot.
func IsLawBookJSON(raw []byte) bool {
	if len(raw) == 0 || len(raw) > maxLawBookJSONBytes {
		return false
	}
	var hdr struct {
		Manifest struct {
			Format string `json:"format"`
		} `json:"manifest"`
	}
	if json.Unmarshal(raw, &hdr) != nil {
		return false
	}
	return hdr.Manifest.Format == LawBookArchiveFormat
}

// VerifyLawBookJSON performs pure offline cryptographic verification of a JSON Rules snapshot.
func VerifyLawBookJSON(raw []byte, expectedIssuerPubHex string) (*LawBookJSONVerifyResult, error) {
	if len(raw) == 0 || len(raw) > maxLawBookJSONBytes {
		return nil, fmt.Errorf("lawbook_json: invalid payload size (%d)", len(raw))
	}
	var doc LawBookDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("lawbook_json: decode document: %w", err)
	}
	manifest := doc.Manifest
	proof := doc.Proof
	if manifest.Format != LawBookArchiveFormat {
		return nil, fmt.Errorf("lawbook_json: unsupported format %q", manifest.Format)
	}
	if err := verifyLawBookILangSources(manifest.ILangBindings, doc.ILangSources); err != nil {
		return nil, err
	}

	normFacts, aboxEntries, factCount, err := canonicalizeTierFacts(doc.FactsByTier)
	if err != nil {
		return nil, err
	}
	aboxIdx, err := abox.BuildShardABoxIndex(aboxEntries)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(aboxIdx.TopRootHex(), manifest.ABoxRoot) {
		return nil, fmt.Errorf("lawbook_json: ABoxRoot mismatch (recomputed %s != manifest %s)", aboxIdx.TopRootHex(), manifest.ABoxRoot)
	}
	if factCount != manifest.FactCount {
		return nil, fmt.Errorf("lawbook_json: factCount mismatch (%d != %d)", factCount, manifest.FactCount)
	}

	rulesDAG, err := reasoning.CompileTieredRulesDAG(doc.RulesByTier)
	if err != nil {
		return nil, fmt.Errorf("lawbook_json: compile rules: %w", err)
	}
	if !strings.EqualFold(rulesDAG.RootHex(), manifest.RulesRoot) {
		return nil, fmt.Errorf("lawbook_json: RulesRoot mismatch (recomputed %s != manifest %s)", rulesDAG.RootHex(), manifest.RulesRoot)
	}
	normRules := make(map[int][]string, len(rulesDAG.RulesByTier))
	ruleCount := 0
	for _, tier := range rulesDAG.TierOrder {
		normRules[tier] = append([]string(nil), rulesDAG.RulesByTier[tier]...)
		ruleCount += len(rulesDAG.RulesByTier[tier])
	}
	if ruleCount != manifest.RuleCount {
		return nil, fmt.Errorf("lawbook_json: ruleCount mismatch (%d != %d)", ruleCount, manifest.RuleCount)
	}

	if err := verifyLawBookPolicyRoot(manifest, doc.PolicyRules); err != nil {
		return nil, err
	}
	sigVerified, err := verifyLawBookManifestSignature(manifest, proof, expectedIssuerPubHex)
	if err != nil {
		return nil, err
	}
	handleVerified, err := verifyLawBookIdentityAndFinger(manifest, proof)
	if err != nil {
		return nil, err
	}
	if err := validateLawBookSemantics(normFacts, aboxIdx, normRules, rulesDAG); err != nil {
		return nil, err
	}
	return &LawBookJSONVerifyResult{
		OK:                true,
		SignatureVerified: sigVerified,
		HandleVerified:    handleVerified,
		Manifest:          manifest,
		FactsByTier:       normFacts,
		RulesByTier:       normRules,
		PolicyRules:       doc.PolicyRules,
		ABoxIndex:         aboxIdx,
		RulesDAG:          rulesDAG,
	}, nil
}

func collectILangBindingsForExport(inBindings []LawBookILangBinding) ([]LawBookILangBinding, map[string]string) {
	var ilangBindings []LawBookILangBinding
	var ilangSources map[string]string
	for idx, b := range inBindings {
		if strings.TrimSpace(b.SourceSHA256) == "" || strings.TrimSpace(b.CompilerVersion) == "" {
			continue
		}
		p := strings.TrimPrefix(strings.TrimSpace(b.Path), "/")
		if p == "" || !strings.HasPrefix(p, "ilang/") {
			p = fmt.Sprintf("ilang/module_%03d_%s.ilang", idx+1, b.SourceSHA256[:min(12, len(b.SourceSHA256))])
		}
		b.Path = p
		if b.Source != "" {
			if ilangSources == nil {
				ilangSources = make(map[string]string)
			}
			ilangSources[p] = b.Source
		}
		ilangBindings = append(ilangBindings, b)
	}
	sort.Slice(ilangBindings, func(i, j int) bool { return ilangBindings[i].Path < ilangBindings[j].Path })
	return ilangBindings, ilangSources
}

func verifyLawBookILangSources(bindings []LawBookILangBinding, sources map[string]string) error {
	for _, ib := range bindings {
		if strings.TrimSpace(ib.CompilerVersion) == "" || strings.TrimSpace(ib.SourceSHA256) == "" {
			return fmt.Errorf("lawbook_json: incomplete iLang binding metadata for %q", ib.Path)
		}
		src, exists := sources[ib.Path]
		if !exists {
			return fmt.Errorf("lawbook_json: missing committed .ilang source %q", ib.Path)
		}
		gotSHA := core.ToHex(core.SHA256([]byte(src)))
		if !strings.EqualFold(gotSHA, ib.SourceSHA256) {
			return fmt.Errorf("lawbook_json: .ilang source %q SHA-256 mismatch (got %s != manifest %s)", ib.Path, gotSHA, ib.SourceSHA256)
		}
	}
	return nil
}

func verifyLawBookIdentityAndFinger(manifest LawBookArchiveManifest, proof LawBookArchiveProof) (bool, error) {
	wantFingerPub := manifest.IssuerPub
	if proof.SignerIdentityPub != "" || proof.SignerIdentitySig != "" {
		if proof.SignerIdentityPub == "" || proof.SignerIdentitySig == "" {
			return false, errors.New("lawbook_json: incomplete signerIdentityPub/signerIdentitySig binding")
		}
		payload := auditIdentityBindPayload(manifest.IssuerPub, proof.ManifestDigest, manifest.IssuerHandle)
		if err := artifactsig.VerifyRaw(proof.SignerIdentityPub, proof.SignerIdentitySig, tagAuditIdentityBindV1, payload); err != nil {
			return false, fmt.Errorf("lawbook_json: signerIdentitySig invalid: %w", err)
		}
		wantFingerPub = strings.ToLower(strings.TrimSpace(proof.SignerIdentityPub))
	}
	if proof.FingerProof == nil {
		return false, nil
	}
	if manifest.IssuerHandle != "" && !strings.EqualFold(manifest.IssuerHandle, proof.FingerProof.Handle) {
		return false, fmt.Errorf("lawbook_json: issuerHandle %q mismatches proof.fingerProof %q", manifest.IssuerHandle, proof.FingerProof.Handle)
	}
	if err := VerifyBfingerHandleProof(context.Background(), proof.FingerProof, wantFingerPub, nil, false); err != nil {
		return false, fmt.Errorf("lawbook_json: embedded bfinger handle proof invalid: %w", err)
	}
	return true, nil
}

func validateLawBookSemantics(
	normFacts map[int][]string,
	aboxIdx *abox.ShardABoxIndex,
	normRules map[int][]string,
	rulesDAG *reasoning.TieredRulesDAG,
) error {
	if err := reasoning.ValidateTieredMonotonicityClosure(normFacts, normRules, nil); err != nil {
		return fmt.Errorf("lawbook_json: monotonicity closure violation: %w", err)
	}
	var allFacts []string
	for _, tier := range aboxIdx.TierOrder {
		allFacts = append(allFacts, normFacts[tier]...)
	}
	var allRules []string
	for _, tier := range rulesDAG.TierOrder {
		allRules = append(allRules, normRules[tier]...)
	}
	if len(allFacts) == 0 && len(allRules) == 0 {
		return nil
	}
	programRules := append([]string(nil), reasoning.BuiltinLawBookRules()...)
	programRules = append(programRules, reasoning.BuiltinTemporalBridgeRulesForFacts(allFacts)...)
	programRules = append(programRules, allRules...)
	rep, err := reasoning.CheckOntologyConsistency(allFacts, programRules)
	if err != nil {
		return fmt.Errorf("lawbook_json: consistency check failed: %w", err)
	}
	if rep != nil && !rep.Consistent {
		reasons := append(append([]string(nil), rep.Conflicts...), rep.DeonticViolations...)
		return fmt.Errorf("lawbook_json: consistency conflict: %s", strings.Join(reasons, "; "))
	}
	return nil
}

func verifyLawBookPolicyRoot(manifest LawBookArchiveManifest, polRules []string) error {
	if len(polRules) == 0 && manifest.PolicyRoot == "" {
		return nil
	}
	polDAG, err := policy.CompilePolicyDAG(polRules)
	if err != nil {
		return fmt.Errorf("lawbook_json: compile policyRules: %w", err)
	}
	if !strings.EqualFold(polDAG.RootHex(), manifest.PolicyRoot) {
		return fmt.Errorf("lawbook_json: PolicyRoot mismatch (recomputed %s != manifest %s)", polDAG.RootHex(), manifest.PolicyRoot)
	}
	if len(polDAG.Rules()) != manifest.PolicyRuleCount {
		return fmt.Errorf("lawbook_json: policyRuleCount mismatch (%d != %d)", len(polDAG.Rules()), manifest.PolicyRuleCount)
	}
	return nil
}

func verifyLawBookManifestSignature(manifest LawBookArchiveManifest, proof LawBookArchiveProof, expectedIssuerPubHex string) (bool, error) {
	digest, err := ComputeLawBookManifestDigest(manifest)
	if err != nil {
		return false, err
	}
	wantHex := hex.EncodeToString(digest)
	if !strings.EqualFold(wantHex, strings.TrimSpace(proof.ManifestDigest)) {
		return false, errors.New("lawbook_json: manifestDigest mismatch")
	}
	pubHex := strings.TrimSpace(manifest.IssuerPub)
	if pubHex == "" || strings.TrimSpace(proof.IssuerSig) == "" {
		return false, errors.New("lawbook_json: signed Rules snapshot requires non-empty issuerPub and issuerSig")
	}
	if len(proof.RotationChain) > 0 {
		genPub := strings.TrimSpace(proof.GenesisIssuerPub)
		if genPub == "" {
			return false, errors.New("lawbook_json: rotationChain present without genesisIssuerPub")
		}
		activePub, rErr := contracts.VerifyRotationCertChain(genPub, proof.RotationChain)
		if rErr != nil {
			return false, fmt.Errorf("lawbook_json: rotationChain invalid: %w", rErr)
		}
		if !strings.EqualFold(activePub, pubHex) {
			return false, fmt.Errorf("lawbook_json: active rotated key %s mismatches manifest issuerPub %s", activePub, pubHex)
		}
	}
	if strings.TrimSpace(expectedIssuerPubHex) != "" {
		want := strings.TrimSpace(expectedIssuerPubHex)
		if !strings.EqualFold(pubHex, want) && !strings.EqualFold(strings.TrimSpace(proof.GenesisIssuerPub), want) {
			return false, errors.New("lawbook_json: issuer pubkey mismatch")
		}
	}
	for _, rp := range proof.RevocationProofs {
		if rp.SMTProof == nil || rp.SMTProof.Included {
			return false, fmt.Errorf("lawbook_json: signer %s is revoked or missing SMT non-revocation proof", rp.KeyID)
		}
		kd := RevocationKeyDigest(rp.KeyID)
		if !strings.EqualFold(rp.SMTProof.KeyHex, hex.EncodeToString(kd[:])) {
			return false, fmt.Errorf("lawbook_json: SMT proof key mismatch for %s", rp.KeyID)
		}
		if err := merkle.VerifySMTProof(rp.SMTProof, strings.TrimSpace(rp.SMTRootHex)); err != nil {
			return false, fmt.Errorf("lawbook_json: invalid SMT non-revocation proof for %s: %w", rp.KeyID, err)
		}
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(proof.IssuerSig))
	if err != nil {
		return false, fmt.Errorf("lawbook_json: invalid issuerSig hex: %w", err)
	}
	if err := core.FastVerifyStrictBytes(pubHex, sigBytes, digest); err != nil {
		return false, fmt.Errorf("lawbook_json: ECDSA signature verification failed: %w", err)
	}
	return true, nil
}

// ReplayQueryAgainstLawBookJSON verifies a signed JSON Rules snapshot offline and
// independently evaluates queryAtom under canonical mangle-go.
func ReplayQueryAgainstLawBookJSON(raw []byte, queryAtom, expectedIssuerPubHex string) (*LawBookReplayResult, error) {
	ver, err := VerifyLawBookJSON(raw, expectedIssuerPubHex)
	if err != nil {
		return nil, err
	}
	qAtom, ok := reasoning.ParseGroundFact(queryAtom)
	if !ok {
		return nil, fmt.Errorf("lawbook_json: invalid query atom %q", queryAtom)
	}

	var facts []reasoning.CommittedFact
	var plainFactAtoms []string
	var seq int64
	for _, tier := range ver.ABoxIndex.TierOrder {
		for _, f := range ver.FactsByTier[tier] {
			seq++
			plainFactAtoms = append(plainFactAtoms, f)
			facts = append(facts, reasoning.CommittedFact{
				Atom: f,
				Ref:  reasoning.FragmentRef{Shard: ver.Manifest.Shard, Seq: seq},
			})
		}
	}
	var rules []reasoning.CommittedRule
	for _, r := range reasoning.BuiltinLawBookRules() {
		rules = append(rules, reasoning.CommittedRule{RuleText: r, RuleHash: reasoning.ComputeRuleHash(r)})
	}
	for _, r := range reasoning.BuiltinTemporalBridgeRulesForFacts(plainFactAtoms) {
		rules = append(rules, reasoning.CommittedRule{RuleText: r, RuleHash: reasoning.ComputeRuleHash(r)})
	}
	for _, tier := range ver.RulesDAG.TierOrder {
		for _, r := range ver.RulesByTier[tier] {
			rules = append(rules, reasoning.CommittedRule{RuleText: r, RuleHash: reasoning.ComputeRuleHash(r), Level: tier})
		}
	}
	for _, r := range ver.PolicyRules {
		rules = append(rules, reasoning.CommittedRule{RuleText: r, RuleHash: reasoning.ComputeRuleHash(r)})
	}

	for _, prohibAtom := range prohibitionProbeAtoms(qAtom.String()) {
		if pStep, pEnt, pErr := reasoning.EntailsWithProof(facts, rules, prohibAtom); pErr == nil && pEnt && pStep != nil {
			d, dErr := reasoning.ComputeDerivationDigest(pStep)
			if dErr != nil {
				return nil, dErr
			}
			return &LawBookReplayResult{
				OK:               true,
				QueryAtom:        qAtom.String(),
				Verdict:          "DENIED",
				Entailed:         false,
				Proof:            pStep,
				DerivationDigest: d,
				Manifest:         ver.Manifest,
			}, nil
		}
	}

	step, entailed, err := reasoning.EntailsWithProof(facts, rules, qAtom.String())
	if err != nil {
		return nil, fmt.Errorf("lawbook_json: replay evaluation failed: %w", err)
	}
	verdict := "UNPROVABLE"
	digest := strings.Repeat("0", 64)
	if entailed && step != nil {
		verdict = "PROVEN"
		d, dErr := reasoning.ComputeDerivationDigest(step)
		if dErr != nil {
			return nil, dErr
		}
		digest = d
	}
	return &LawBookReplayResult{
		OK:               true,
		QueryAtom:        qAtom.String(),
		Verdict:          verdict,
		Entailed:         entailed,
		Proof:            step,
		DerivationDigest: digest,
		Manifest:         ver.Manifest,
	}, nil
}

func prohibitionProbeAtoms(queryAtom string) []string {
	q := strings.TrimSpace(queryAtom)
	idx := strings.IndexByte(q, '(')
	if idx <= 0 {
		return nil
	}
	pred := q[:idx]
	args := q[idx:]
	return []string{
		"forbid_" + pred + args,
		"prohibit_" + pred + args,
		"prohibited_" + pred + args,
		"forbid(" + q + ")",
	}
}
