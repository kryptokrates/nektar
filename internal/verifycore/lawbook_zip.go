package verifycore

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/abox"
)

const (
	// LawBookArchiveFormat identifies standard `.zip` Rules archives containing plain `.mg` files
	// alongside `.nektar/manifest.json` and `.nektar/proof.json`.
	LawBookArchiveFormat = "nektar-lawbook-archive/v2"

	lawBookTruthNote = "These signed Rules prove the exact committed ground atoms, Horn clauses, and PolicyDAG roots recorded at export time using cryptographic selective disclosure (not zero-knowledge SNARKs). They do not prove external real-world truth."

	maxLawBookZipEntries    = 512
	maxLawBookZipTotalBytes = 32 << 20
)

var tagLawBookZipV2 = []byte("nektar:lawbook-zip:v2")

// LawBookILangBinding binds an authored `.ilang` source file's SHA-256, exact CompilerVersion, and
// compiled `.mg` bytecode SHA-256 inside the ECDSA-signed `.zip` Rules manifest so auditors can
// verify Compile(source.ilang, compilerVersion) == compiled.mg bit-for-bit offline.
type LawBookILangBinding struct {
	Path             string `json:"path"`
	SourceSHA256     string `json:"sourceSha256"`
	CompilerVersion  string `json:"compilerVersion"`
	CompiledMGSHA256 string `json:"compiledMgSha256"`
	Source           string `json:"-"` // exported as raw file inside the .zip archive under Path
}

// LawBookArchiveManifest summarizes a standard `.zip` Rules snapshot.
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

// LawBookArchiveProof binds the manifest digest via ECDSA and includes per-tier ABox & RulesDAG commitments
// plus optional §19 key-rotation chain, non-revocation SMT proofs, & offline bfinger handle SPV proof.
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

// LawBookZipInput holds plain ground Mangle atoms, stratified Horn clauses, and PolicyDAG rules
// to package into a deterministic, human-readable, offline-verifiable `.zip` Rules archive.
type LawBookZipInput struct {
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

// LawBookZipVerifyResult reports offline verification of a `.zip` Rules archive.
type LawBookZipVerifyResult struct {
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

// LawBookReplayResult reports independent offline query replay against a full signed `.zip` Rules snapshot.
type LawBookReplayResult struct {
	OK               bool                      `json:"ok"`
	QueryAtom        string                    `json:"queryAtom"`
	Verdict          string                    `json:"verdict"` // "PROVEN" | "UNPROVABLE"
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
	return core.DSHA256(core.Concat(tagLawBookZipV2, raw)), nil
}

// BuildABoxEntryFromGroundAtom constructs a canonical core.ABoxEntry for any ground Mangle atom,
// encoding fixed-width 8-byte big-endian epochs for `asserted_fact/3` and `retracted_key/2`.
func BuildABoxEntryFromGroundAtom(tier int, atomStr, factHDP string) abox.ABoxEntry {
	atom, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return abox.ABoxEntry{
			Tier:      tier,
			Predicate: "unknown",
			OrderKey:  abox.BuildABoxOrderKey("unknown", atomStr),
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
		if ep, err := strconv.ParseUint(args[2], 10, 64); err == nil {
			return abox.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  abox.BuildRevisionOrderKey(pred, trimQuotes(args[0]), ep, trimQuotes(args[1])),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	if pred == "retracted_key" && len(atom.Args) == 2 {
		if ep, err := strconv.ParseUint(args[1], 10, 64); err == nil {
			return abox.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  abox.BuildRevisionOrderKey(pred, trimQuotes(args[0]), ep, ""),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	return abox.ABoxEntry{
		Tier:      tier,
		Predicate: pred,
		OrderKey:  abox.BuildABoxOrderKey(pred, args...),
		Atom:      atom.String(),
		FactHDP:   factHDP,
	}
}

func trimQuotes(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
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
				return nil, nil, 0, fmt.Errorf("lawbook_zip: tier %d contains non-ground fact %q", tier, s)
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

func collectSortedZipTiers(factsByTier, rulesByTier map[int][]string) []int {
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

// ExportLawBookZip builds a deterministic, plain-`.mg` standard `.zip` Rules archive (`nektar-lawbook-archive/v2`)
// committing per-tier `ABoxRoot`, per-tier `RulesRoot`, and v2 `PolicyRoot` under an optional ECDSA signature.
func ExportLawBookZip(in LawBookZipInput) ([]byte, *LawBookArchiveManifest, error) {
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		return nil, nil, errors.New("lawbook_zip: shard is required")
	}
	normFacts, aboxEntries, factCount, err := canonicalizeTierFacts(in.FactsByTier)
	if err != nil {
		return nil, nil, err
	}
	aboxIdx, err := abox.BuildShardABoxIndex(aboxEntries)
	if err != nil {
		return nil, nil, fmt.Errorf("lawbook_zip: build ABoxIndex: %w", err)
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(in.RulesByTier)
	if err != nil {
		return nil, nil, fmt.Errorf("lawbook_zip: compile TieredRulesDAG: %w", err)
	}
	var polRoot string
	var polRules []string
	if len(in.PolicyRules) > 0 {
		polDAG, pErr := policy.CompilePolicyDAG(in.PolicyRules)
		if pErr != nil {
			return nil, nil, fmt.Errorf("lawbook_zip: compile PolicyDAG: %w", pErr)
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
	var ilangBindings []LawBookILangBinding
	for idx, b := range in.ILangBindings {
		if strings.TrimSpace(b.SourceSHA256) == "" || strings.TrimSpace(b.CompilerVersion) == "" {
			continue
		}
		p := strings.TrimPrefix(strings.TrimSpace(b.Path), "/")
		if p == "" || !strings.HasPrefix(p, "ilang/") {
			p = fmt.Sprintf("ilang/module_%03d_%s.ilang", idx+1, b.SourceSHA256[:min(12, len(b.SourceSHA256))])
		}
		b.Path = p
		ilangBindings = append(ilangBindings, b)
	}
	sort.Slice(ilangBindings, func(i, j int) bool { return ilangBindings[i].Path < ilangBindings[j].Path })

	manifest := LawBookArchiveManifest{
		Format:          LawBookArchiveFormat,
		Shard:           shard,
		ExportedAt:      exportedAt,
		Tiers:           collectSortedZipTiers(normFacts, normRules),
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
			return nil, nil, fmt.Errorf("lawbook_zip: sign manifest: %w", sErr)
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

	zipBytes, err := encodeLawBookZipBytes(manifest, proof, normFacts, normRules, polRules, ilangBindings)
	if err != nil {
		return nil, nil, err
	}
	return zipBytes, &manifest, nil
}

func encodeLawBookZipBytes(
	manifest LawBookArchiveManifest,
	proof LawBookArchiveProof,
	factsByTier map[int][]string,
	rulesByTier map[int][]string,
	polRules []string,
	ilangBindings []LawBookILangBinding,
) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeEntry := func(name string, data []byte) error {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Modified: time.Unix(manifest.ExportedAt, 0).UTC(),
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}

	readme := fmt.Sprintf(
		"# Nektar Rules — %s\n\n- Format: `%s`\n- Ground Facts: `%d`\n- Stratified Rules: `%d`\n- PolicyDAG Rules: `%d`\n- ABoxRoot: `%s`\n- RulesRoot: `%s`\n- PolicyRoot: `%s`\n\n> %s\n",
		manifest.Shard, manifest.Format, manifest.FactCount, manifest.RuleCount, manifest.PolicyRuleCount,
		manifest.ABoxRoot, manifest.RulesRoot, manifest.PolicyRoot, manifest.TruthNote,
	)
	if err := writeEntry("README.md", []byte(readme)); err != nil {
		return nil, err
	}

	factTiers := make([]int, 0, len(factsByTier))
	for t := range factsByTier {
		factTiers = append(factTiers, t)
	}
	sort.Ints(factTiers)
	for _, tier := range factTiers {
		var sb strings.Builder
		for _, f := range factsByTier[tier] {
			sb.WriteString(f)
			sb.WriteString(".\n")
		}
		if err := writeEntry(fmt.Sprintf("facts/tier_%d.mg", tier), []byte(sb.String())); err != nil {
			return nil, err
		}
	}

	ruleTiers := make([]int, 0, len(rulesByTier))
	for t := range rulesByTier {
		ruleTiers = append(ruleTiers, t)
	}
	sort.Ints(ruleTiers)
	for _, tier := range ruleTiers {
		var sb strings.Builder
		for _, r := range rulesByTier[tier] {
			sb.WriteString(r)
			sb.WriteByte('\n')
		}
		if err := writeEntry(fmt.Sprintf("rules/tier_%d.mg", tier), []byte(sb.String())); err != nil {
			return nil, err
		}
	}

	if len(polRules) > 0 {
		var sb strings.Builder
		for _, r := range polRules {
			sb.WriteString(r)
			sb.WriteByte('\n')
		}
		if err := writeEntry("policies/policy_dag.mg", []byte(sb.String())); err != nil {
			return nil, err
		}
	}

	for _, b := range ilangBindings {
		if b.Source != "" {
			normSrc := strings.ReplaceAll(strings.TrimPrefix(b.Source, "\xef\xbb\xbf"), "\r\n", "\n")
			if err := writeEntry(b.Path, []byte(normSrc)); err != nil {
				return nil, err
			}
		}
	}

	manJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeEntry(".nektar/manifest.json", manJSON); err != nil {
		return nil, err
	}
	proofJSON, err := json.MarshalIndent(proof, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeEntry(".nektar/proof.json", proofJSON); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
