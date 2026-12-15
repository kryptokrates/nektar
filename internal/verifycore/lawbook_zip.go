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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/artifactsig"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

const (
	// LawBookArchiveFormat identifies standard `.zip` Law Book archives containing plain `.mg` files
	// alongside `.nektar/manifest.json` and `.nektar/proof.json`.
	LawBookArchiveFormat = "nektar-lawbook-archive/v2"

	lawBookTruthNote = "This signed Law Book proves the exact committed ground atoms, Horn clauses, and PolicyDAG roots recorded at export time using cryptographic selective disclosure (not zero-knowledge SNARKs). It does not prove external real-world truth."

	maxLawBookZipEntries    = 512
	maxLawBookZipTotalBytes = 32 << 20
)

var tagLawBookZipV2 = []byte("nektar:lawbook-zip:v2")

// LawBookILangBinding binds an authored `.ilang` source file's SHA-256, exact CompilerVersion, and
// compiled `.mg` bytecode SHA-256 inside the ECDSA-signed `.zip` Law Book manifest so auditors can
// verify Compile(source.ilang, compilerVersion) == compiled.mg bit-for-bit offline.
type LawBookILangBinding struct {
	Path             string `json:"path"`
	SourceSHA256     string `json:"sourceSha256"`
	CompilerVersion  string `json:"compilerVersion"`
	CompiledMGSHA256 string `json:"compiledMgSha256"`
	Source           string `json:"-"` // exported as raw file inside the .zip archive under Path
}

// LawBookArchiveManifest summarizes a standard `.zip` Law Book snapshot.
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
	ABoxTierCommitments  []core.ABoxTierCommitment       `json:"aboxTierCommitments,omitempty"`
	TierRulesCommitments []reasoning.TierRulesCommitment `json:"tierRulesCommitments,omitempty"`
}

// LawBookZipInput holds plain ground Mangle atoms, stratified Horn clauses, and PolicyDAG rules
// to package into a deterministic, human-readable, offline-verifiable `.zip` Law Book archive.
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

// LawBookZipVerifyResult reports offline verification of a `.zip` Law Book archive.
type LawBookZipVerifyResult struct {
	OK                bool                      `json:"ok"`
	SignatureVerified bool                      `json:"signatureVerified"`
	HandleVerified    bool                      `json:"handleVerified,omitempty"`
	Manifest          LawBookArchiveManifest    `json:"manifest"`
	FactsByTier       map[int][]string          `json:"factsByTier"`
	RulesByTier       map[int][]string          `json:"rulesByTier"`
	PolicyRules       []string                  `json:"policyRules,omitempty"`
	ABoxIndex         *core.ShardABoxIndex      `json:"-"`
	RulesDAG          *reasoning.TieredRulesDAG `json:"-"`
	Reason            string                    `json:"reason,omitempty"`
}

// LawBookReplayResult reports independent offline query replay against a full signed `.zip` Law Book snapshot.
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
func BuildABoxEntryFromGroundAtom(tier int, atomStr, factHDP string) core.ABoxEntry {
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
		if ep, err := strconv.ParseUint(args[2], 10, 64); err == nil {
			return core.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  core.BuildRevisionOrderKey(pred, trimQuotes(args[0]), ep, trimQuotes(args[1])),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	if pred == "retracted_key" && len(atom.Args) == 2 {
		if ep, err := strconv.ParseUint(args[1], 10, 64); err == nil {
			return core.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  core.BuildRevisionOrderKey(pred, trimQuotes(args[0]), ep, ""),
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

func trimQuotes(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

func canonicalizeTierFacts(factsByTier map[int][]string) (map[int][]string, map[int][]core.ABoxEntry, int, error) {
	norm := make(map[int][]string, len(factsByTier))
	entries := make(map[int][]core.ABoxEntry, len(factsByTier))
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

// ExportLawBookZip builds a deterministic, plain-`.mg` standard `.zip` Law Book archive (`nektar-lawbook-archive/v2`)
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
	aboxIdx, err := core.BuildShardABoxIndex(aboxEntries)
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
	var aboxTierCommits []core.ABoxTierCommitment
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
		"# Nektar Law Book — %s\n\n- Format: `%s`\n- Ground Facts: `%d`\n- Stratified Rules: `%d`\n- PolicyDAG Rules: `%d`\n- ABoxRoot: `%s`\n- RulesRoot: `%s`\n- PolicyRoot: `%s`\n\n> %s\n",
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

// VerifyLawBookZip performs 100% pure offline cryptographic verification of a `.zip` Law Book archive
// (zero SQLite, zero daemon, WASM-compatible). It recomputes ABoxRoot, RulesRoot, and PolicyRoot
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
	aboxIdx, err := core.BuildShardABoxIndex(aboxEntries)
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

// IsLawBookZip reports whether zipBytes is a standard Nektar Law Book `.zip` archive (`nektar-lawbook-archive/v2`).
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
	return hdr.Format == LawBookArchiveFormat || hdr.Format == "nektar-lawbook/v1"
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
		return false, errors.New("lawbook_zip: signed Law Book requires non-empty issuerPub and issuerSig")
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
		if err := core.VerifySMTProof(rp.SMTProof, strings.TrimSpace(rp.SMTRootHex)); err != nil {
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

// ReplayQueryAgainstLawBookZip verifies a complete signed `.zip` Law Book snapshot offline and
// independently evaluates `queryAtom` under canonical mangle-go (including BuiltinLawBookRules).
// Enables 100% independent third-party verification of `UNPROVABLE` verdicts in CLI and verifycore.wasm.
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
