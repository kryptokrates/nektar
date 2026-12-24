package verifycore

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/artifactsig"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/merkle"
)

func readLawBookZipEntries(zipBytes []byte) (map[string][]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("lawbook_zip: open zip: %w", err)
	}
	if len(zr.File) > maxLawBookZipEntries {
		return nil, fmt.Errorf("lawbook_zip: too many zip entries (%d > %d)", len(zr.File), maxLawBookZipEntries)
	}
	files := make(map[string][]byte, len(zr.File))
	var totalBytes int64
	for _, f := range zr.File {
		if strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") {
			return nil, fmt.Errorf("lawbook_zip: unsafe path %q", f.Name)
		}
		rc, oErr := f.Open()
		if oErr != nil {
			return nil, oErr
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, maxLawBookZipTotalBytes-totalBytes+1))
		_ = rc.Close()
		if rErr != nil {
			return nil, rErr
		}
		totalBytes += int64(len(data))
		if totalBytes > maxLawBookZipTotalBytes {
			return nil, errors.New("lawbook_zip: archive exceeds maximum decoded size")
		}
		files[f.Name] = data
	}
	return files, nil
}

func parseTierFileNumber(name, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false
	}
	rest, ok = strings.CutSuffix(rest, ".mg")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 || n > 100 {
		return 0, false
	}
	return n, true
}

func parseMangleLines(raw []byte) []string {
	var out []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "%") {
			continue
		}
		out = append(out, s)
	}
	return out
}

// VerifyLawBookZip performs 100% pure offline cryptographic verification of a `.zip` Rules archive
// (zero SQLite, zero daemon). It recomputes ABoxRoot, RulesRoot, and PolicyRoot
// straight from the human-readable `.mg` files and verifies the ECDSA manifest signature.
func VerifyLawBookZip(zipBytes []byte, expectedIssuerPubHex string) (*LawBookZipVerifyResult, error) {
	files, err := readLawBookZipEntries(zipBytes)
	if err != nil {
		return nil, err
	}
	manBytes, ok := files[".nektar/manifest.json"]
	if !ok {
		return nil, errors.New("lawbook_zip: missing .nektar/manifest.json")
	}
	proofBytes, ok := files[".nektar/proof.json"]
	if !ok {
		return nil, errors.New("lawbook_zip: missing .nektar/proof.json")
	}
	var manifest LawBookArchiveManifest
	if err := json.Unmarshal(manBytes, &manifest); err != nil {
		return nil, fmt.Errorf("lawbook_zip: decode manifest: %w", err)
	}
	if manifest.Format != LawBookArchiveFormat {
		return nil, fmt.Errorf("lawbook_zip: unsupported format %q", manifest.Format)
	}
	for _, ib := range manifest.ILangBindings {
		if strings.TrimSpace(ib.CompilerVersion) == "" || strings.TrimSpace(ib.SourceSHA256) == "" {
			return nil, fmt.Errorf("lawbook_zip: incomplete iLang binding metadata for %q", ib.Path)
		}
		rawILang, exists := files[ib.Path]
		if !exists {
			return nil, fmt.Errorf("lawbook_zip: missing committed .ilang source file %q", ib.Path)
		}
		gotSHA := core.ToHex(core.SHA256(rawILang))
		if !strings.EqualFold(gotSHA, ib.SourceSHA256) {
			return nil, fmt.Errorf("lawbook_zip: .ilang source %q SHA-256 mismatch (got %s != manifest %s)", ib.Path, gotSHA, ib.SourceSHA256)
		}
		if mgSHA := strings.TrimSpace(ib.CompiledMGSHA256); mgSHA != "" {
			mgPath := strings.TrimSuffix(ib.Path, ".ilang") + ".mg"
			if rawMG, okMG := files[mgPath]; okMG {
				gotMGSHA := core.ToHex(core.SHA256(rawMG))
				if !strings.EqualFold(gotMGSHA, mgSHA) {
					return nil, fmt.Errorf("lawbook_zip: compiled .mg %q SHA-256 mismatch (got %s != manifest %s)", mgPath, gotMGSHA, mgSHA)
				}
			}
		}
	}
	var proof LawBookArchiveProof
	if err := json.Unmarshal(proofBytes, &proof); err != nil {
		return nil, fmt.Errorf("lawbook_zip: decode proof: %w", err)
	}

	rawFactsByTier := make(map[int][]string)
	rawRulesByTier := make(map[int][]string)
	var polRules []string
	for name, data := range files {
		if tier, okF := parseTierFileNumber(name, "facts/tier_"); okF {
			rawFactsByTier[tier] = append(rawFactsByTier[tier], parseMangleLines(data)...)
		} else if tier, okR := parseTierFileNumber(name, "rules/tier_"); okR {
			rawRulesByTier[tier] = append(rawRulesByTier[tier], parseMangleLines(data)...)
		} else if name == "policies/policy_dag.mg" {
			polRules = parseMangleLines(data)
		}
	}

	normFacts, aboxEntries, factCount, err := canonicalizeTierFacts(rawFactsByTier)
	if err != nil {
		return nil, err
	}
	aboxIdx, err := abox.BuildShardABoxIndex(aboxEntries)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(aboxIdx.TopRootHex(), manifest.ABoxRoot) {
		return nil, fmt.Errorf("lawbook_zip: ABoxRoot mismatch (recomputed %s != manifest %s)", aboxIdx.TopRootHex(), manifest.ABoxRoot)
	}
	if factCount != manifest.FactCount {
		return nil, fmt.Errorf("lawbook_zip: factCount mismatch (%d != %d)", factCount, manifest.FactCount)
	}

	rulesDAG, err := reasoning.CompileTieredRulesDAG(rawRulesByTier)
	if err != nil {
		return nil, fmt.Errorf("lawbook_zip: compile rules: %w", err)
	}
	if !strings.EqualFold(rulesDAG.RootHex(), manifest.RulesRoot) {
		return nil, fmt.Errorf("lawbook_zip: RulesRoot mismatch (recomputed %s != manifest %s)", rulesDAG.RootHex(), manifest.RulesRoot)
	}
	normRules := make(map[int][]string, len(rulesDAG.RulesByTier))
	ruleCount := 0
	for _, tier := range rulesDAG.TierOrder {
		normRules[tier] = append([]string(nil), rulesDAG.RulesByTier[tier]...)
		ruleCount += len(rulesDAG.RulesByTier[tier])
	}
	if ruleCount != manifest.RuleCount {
		return nil, fmt.Errorf("lawbook_zip: ruleCount mismatch (%d != %d)", ruleCount, manifest.RuleCount)
	}

	if err := verifyLawBookPolicyRoot(manifest, polRules); err != nil {
		return nil, err
	}
	sigVerified, err := verifyLawBookManifestSignature(manifest, proof, expectedIssuerPubHex)
	if err != nil {
		return nil, err
	}
	handleVerified := false
	wantFingerPub := manifest.IssuerPub
	if proof.SignerIdentityPub != "" || proof.SignerIdentitySig != "" {
		if proof.SignerIdentityPub == "" || proof.SignerIdentitySig == "" {
			return nil, errors.New("lawbook_zip: incomplete signerIdentityPub/signerIdentitySig binding")
		}
		payload := auditIdentityBindPayload(manifest.IssuerPub, proof.ManifestDigest, manifest.IssuerHandle)
		if err := artifactsig.VerifyRaw(proof.SignerIdentityPub, proof.SignerIdentitySig, tagAuditIdentityBindV1, payload); err != nil {
			return nil, fmt.Errorf("lawbook_zip: signerIdentitySig invalid: %w", err)
		}
		wantFingerPub = strings.ToLower(strings.TrimSpace(proof.SignerIdentityPub))
	}
	if proof.FingerProof != nil {
		if manifest.IssuerHandle != "" && !strings.EqualFold(manifest.IssuerHandle, proof.FingerProof.Handle) {
			return nil, fmt.Errorf("lawbook_zip: issuerHandle %q mismatches proof.fingerProof %q", manifest.IssuerHandle, proof.FingerProof.Handle)
		}
		if err := VerifyBfingerHandleProof(context.Background(), proof.FingerProof, wantFingerPub, nil, false); err != nil {
			return nil, fmt.Errorf("lawbook_zip: embedded bfinger handle proof invalid: %w", err)
		}
		handleVerified = true
	}
	if err := validateLawBookZipSemantics(normFacts, aboxIdx, normRules, rulesDAG); err != nil {
		return nil, err
	}
	return &LawBookZipVerifyResult{
		OK:                true,
		SignatureVerified: sigVerified,
		HandleVerified:    handleVerified,
		Manifest:          manifest,
		FactsByTier:       normFacts,
		RulesByTier:       normRules,
		PolicyRules:       polRules,
		ABoxIndex:         aboxIdx,
		RulesDAG:          rulesDAG,
	}, nil
}

func validateLawBookZipSemantics(
	normFacts map[int][]string,
	aboxIdx *abox.ShardABoxIndex,
	normRules map[int][]string,
	rulesDAG *reasoning.TieredRulesDAG,
) error {
	if err := reasoning.ValidateTieredMonotonicityClosure(normFacts, normRules, nil); err != nil {
		return fmt.Errorf("lawbook_zip: monotonicity closure violation: %w", err)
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
		return fmt.Errorf("lawbook_zip: consistency check failed: %w", err)
	}
	if rep != nil && !rep.Consistent {
		reasons := append(append([]string(nil), rep.Conflicts...), rep.DeonticViolations...)
		return fmt.Errorf("lawbook_zip: consistency conflict: %s", strings.Join(reasons, "; "))
	}
	return nil
}

func verifyLawBookPolicyRoot(manifest LawBookArchiveManifest, polRules []string) error {
	if len(polRules) == 0 && manifest.PolicyRoot == "" {
		return nil
	}
	polDAG, err := policy.CompilePolicyDAG(polRules)
	if err != nil {
		return fmt.Errorf("lawbook_zip: compile policy_dag.mg: %w", err)
	}
	if !strings.EqualFold(polDAG.RootHex(), manifest.PolicyRoot) {
		return fmt.Errorf("lawbook_zip: PolicyRoot mismatch (recomputed %s != manifest %s)", polDAG.RootHex(), manifest.PolicyRoot)
	}
	if len(polDAG.Rules()) != manifest.PolicyRuleCount {
		return fmt.Errorf("lawbook_zip: policyRuleCount mismatch (%d != %d)", len(polDAG.Rules()), manifest.PolicyRuleCount)
	}
	return nil
}

// IsLawBookZip reports whether zipBytes is a standard Nektar Rules `.zip` archive (`nektar-lawbook-archive/v2`).
func IsLawBookZip(zipBytes []byte) bool {
	files, err := readLawBookZipEntries(zipBytes)
	if err != nil {
		return false
	}
	manBytes, ok := files[".nektar/manifest.json"]
	if !ok {
		return false
	}
	var hdr struct {
		Format string `json:"format"`
	}
	if json.Unmarshal(manBytes, &hdr) != nil {
		return false
	}
	return hdr.Format == LawBookArchiveFormat
}

func verifyLawBookManifestSignature(manifest LawBookArchiveManifest, proof LawBookArchiveProof, expectedIssuerPubHex string) (bool, error) {
	digest, err := ComputeLawBookManifestDigest(manifest)
	if err != nil {
		return false, err
	}
	wantHex := hex.EncodeToString(digest)
	if !strings.EqualFold(wantHex, strings.TrimSpace(proof.ManifestDigest)) {
		return false, errors.New("lawbook_zip: manifestDigest mismatch in .nektar/proof.json")
	}
	pubHex := strings.TrimSpace(manifest.IssuerPub)
	if pubHex == "" || strings.TrimSpace(proof.IssuerSig) == "" {
		return false, errors.New("lawbook_zip: signed Rules archive requires non-empty issuerPub and issuerSig")
	}
	if len(proof.RotationChain) > 0 {
		genPub := strings.TrimSpace(proof.GenesisIssuerPub)
		if genPub == "" {
			return false, errors.New("lawbook_zip: rotationChain present without genesisIssuerPub")
		}
		activePub, rErr := contracts.VerifyRotationCertChain(genPub, proof.RotationChain)
		if rErr != nil {
			return false, fmt.Errorf("lawbook_zip: rotationChain invalid: %w", rErr)
		}
		if !strings.EqualFold(activePub, pubHex) {
			return false, fmt.Errorf("lawbook_zip: active rotated key %s mismatches manifest issuerPub %s", activePub, pubHex)
		}
	}
	if strings.TrimSpace(expectedIssuerPubHex) != "" {
		want := strings.TrimSpace(expectedIssuerPubHex)
		if !strings.EqualFold(pubHex, want) && !strings.EqualFold(strings.TrimSpace(proof.GenesisIssuerPub), want) {
			return false, errors.New("lawbook_zip: issuer pubkey mismatch")
		}
	}
	for _, rp := range proof.RevocationProofs {
		if rp.SMTProof == nil || rp.SMTProof.Included {
			return false, fmt.Errorf("lawbook_zip: signer %s is revoked or missing SMT non-revocation proof", rp.KeyID)
		}
		kd := RevocationKeyDigest(rp.KeyID)
		if !strings.EqualFold(rp.SMTProof.KeyHex, hex.EncodeToString(kd[:])) {
			return false, fmt.Errorf("lawbook_zip: SMT proof key mismatch for %s", rp.KeyID)
		}
		if err := merkle.VerifySMTProof(rp.SMTProof, strings.TrimSpace(rp.SMTRootHex)); err != nil {
			return false, fmt.Errorf("lawbook_zip: invalid SMT non-revocation proof for %s: %w", rp.KeyID, err)
		}
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(proof.IssuerSig))
	if err != nil {
		return false, fmt.Errorf("lawbook_zip: invalid issuerSig hex: %w", err)
	}
	if err := core.FastVerifyStrictBytes(pubHex, sigBytes, digest); err != nil {
		return false, fmt.Errorf("lawbook_zip: ECDSA signature verification failed: %w", err)
	}
	return true, nil
}

// ReplayQueryAgainstLawBookZip verifies a complete signed `.zip` Rules snapshot offline and
// independently evaluates `queryAtom` under canonical mangle-go (including BuiltinLawBookRules).
// Enables 100% independent third-party verification of `UNPROVABLE` verdicts in CLI and verifycore.
func ReplayQueryAgainstLawBookZip(zipBytes []byte, queryAtom, expectedIssuerPubHex string) (*LawBookReplayResult, error) {
	ver, err := VerifyLawBookZip(zipBytes, expectedIssuerPubHex)
	if err != nil {
		return nil, err
	}
	qAtom, ok := reasoning.ParseGroundFact(queryAtom)
	if !ok {
		return nil, fmt.Errorf("lawbook_zip: invalid query atom %q", queryAtom)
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

	// Enforce 3-valued prohibition evaluation matching live Judge semantics.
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
		return nil, fmt.Errorf("lawbook_zip: replay evaluation failed: %w", err)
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
