package judge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

const (
	kindILangActiveGrant = "ilang-active-grant"
	kindILangBinding     = "ilang-binding"
	kindGateChainObs     = "gate-chain-obs"
	defaultILangGrantTTL = 5 * 60 // 5-minute single-use window after operator approval
)

// ErrProvenanceSignatureRequired is returned when a Working Memory Space sync (`soul/soul.md` / `memory/*.md`)
// attempts to install L0 `::BOUNDARY`, `::EXCLUDE`, `::RULE`, or `::POLICY` blocks without a valid BRC-100
// Owner ECDSA signature verified directly by the Rules (Trap 3).
var ErrProvenanceSignatureRequired = errors.New("ERR_PROVENANCE_SIGNATURE_REQUIRED: Space-to-Judge L0 boundary/rule sync requires a valid BRC-100 Owner signature on every governance block")

var (
	ilangGrantMu   sync.Mutex
	ilangBindingMu sync.Mutex
)

type persistedILangBinding struct {
	Path             string                  `json:"path"`
	SourceSHA256     string                  `json:"sourceSha256"`
	CompilerVersion  string                  `json:"compilerVersion"`
	CompiledMGSHA256 string                  `json:"compiledMgSha256"`
	Source           string                  `json:"source,omitempty"`
	SealedSource     *lattice.SealedEnvelope `json:"sealedSource,omitempty"`
	Tier             int                     `json:"tier,omitempty"`
	HasPolicy        bool                    `json:"hasPolicy,omitempty"`
}

func (s *Service) recordShardILangBinding(shard, rawPath, src string, unit *ilangcore.CompiledUnit, tier int) {
	if s == nil || s.db == nil || unit == nil || strings.TrimSpace(src) == "" {
		return
	}
	// Security invariant (C-04): Locked Vault (tier >= 80) and ::POLICY raw .ilang NEVER persist in KV or export.
	// Working Memory (0 < tier < 80) is sealed via GGM CLKA at rest so zero plaintext resides in unencrypted KV
	// and scoped KeyRing exports unlock ONLY bindings granted by the caller's KeyRing.
	if tier >= 80 || len(unit.PolicyDAGRules) > 0 {
		return
	}
	ilangBindingMu.Lock()
	defer ilangBindingMu.Unlock()

	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	cleanName := path.Base(strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/"))
	if cleanName == "" || cleanName == "." || cleanName == "/" {
		cleanName = "module_" + unit.SourceSHA256[:12] + ".ilang"
	}
	if !strings.HasSuffix(strings.ToLower(cleanName), ".ilang") {
		cleanName += ".ilang"
	}
	zipPath := "ilang/" + cleanName

	entry := persistedILangBinding{
		Path:             zipPath,
		SourceSHA256:     unit.SourceSHA256,
		CompilerVersion:  unit.CompilerVersion,
		CompiledMGSHA256: unit.CompiledMGSHA256,
		Tier:             tier,
		HasPolicy:        len(unit.PolicyDAGRules) > 0,
	}
	if tier > 0 {
		if s.lattice == nil {
			return
		}
		var cid [32]byte
		copy(cid[:], core.SHA256([]byte(src)))
		env, k, sErr := s.lattice.SealFragmentGGM(context.Background(), lattice.GGMSealInput{
			Shard:     sh,
			Level:     tier,
			Domain:    lattice.DefaultDomain,
			ContentID: cid,
			Plaintext: []byte(src),
		})
		core.Zero32Array(&k)
		if sErr != nil || env == nil {
			return
		}
		entry.SealedSource = env
	} else {
		entry.Source = src
	}
	_ = s.appendKeyedStateFrag(context.Background(), PoliciesShard, kindILangBinding, sh, entry)
}

func (s *Service) openPersistedILangBindingSource(
	ctx context.Context,
	b persistedILangBinding,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	isScopedExport bool,
) (string, bool) {
	if b.Tier >= 80 || b.HasPolicy {
		return "", false
	}
	if b.SealedSource == nil {
		if isScopedExport && b.Tier > 0 {
			return "", false
		}
		return b.Source, strings.TrimSpace(b.Source) != ""
	}
	if isScopedExport {
		if kr == nil {
			return "", false
		}
		plain, ok, err := lattice.OpenWithKeyRing(b.SealedSource, kr, manifests)
		if err != nil || !ok {
			return "", false
		}
		return string(plain), strings.TrimSpace(string(plain)) != ""
	}
	if s.lattice == nil {
		return "", false
	}
	plain, err := s.lattice.OpenFragmentGGMForOwner(ctx, b.SealedSource)
	if err != nil {
		return "", false
	}
	return string(plain), strings.TrimSpace(string(plain)) != ""
}

func (s *Service) loadShardILangBindingsForExport(ctx context.Context, shard string, kr *lattice.KeyRing, manifests map[string]*lattice.Manifest, isScopedExport bool) []verifycore.LawBookILangBinding {
	if s == nil || s.db == nil {
		return nil
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	var list []persistedILangBinding
	s.replayStateFrags(PoliciesShard, kindILangBinding, func(key string, payload json.RawMessage) {
		var entry persistedILangBinding
		if key != sh || json.Unmarshal(payload, &entry) != nil {
			return
		}
		for i := range list {
			if list[i].Path == entry.Path || list[i].SourceSHA256 == entry.SourceSHA256 {
				list[i] = entry
				return
			}
		}
		list = append(list, entry)
	})
	if len(list) == 0 {
		return nil
	}
	out := make([]verifycore.LawBookILangBinding, 0, len(list))
	for _, b := range list {
		src, ok := s.openPersistedILangBindingSource(ctx, b, kr, manifests, isScopedExport)
		if !ok {
			continue
		}
		if isScopedExport && strings.Contains(strings.ToUpper(src), "::POLICY") {
			continue
		}
		out = append(out, verifycore.LawBookILangBinding{
			Path:             b.Path,
			SourceSHA256:     b.SourceSHA256,
			CompilerVersion:  b.CompilerVersion,
			CompiledMGSHA256: b.CompiledMGSHA256,
			Source:           src,
		})
	}
	return out
}

type ilangJudgeEscalationPayload struct {
	Shard                string            `json:"shard"`
	QueryAtom            string            `json:"queryAtom"`
	ProhibitionQueryAtom string            `json:"prohibitionQueryAtom,omitempty"`
	ActorPubHex          string            `json:"actorPubHex"`
	ClearanceRoot        string            `json:"clearanceRoot"`
	RulesRoot            string            `json:"rulesRoot"`
	PolicyRoot           string            `json:"policyRoot"`
	RevocationSMTRoot    string            `json:"revocationSmtRoot"`
	Mode                 string            `json:"mode"`
	Reason               string            `json:"reason"`
	ContextAttrs         map[string]string `json:"contextAttrs,omitempty"`
}

type ilangApprovedGrant struct {
	EscalationID      string `json:"escalationId"`
	Shard             string `json:"shard"`
	ActorPubHex       string `json:"actorPubHex"`
	QueryAtom         string `json:"queryAtom"`
	RulesRoot         string `json:"rulesRoot"`
	PolicyRoot        string `json:"policyRoot"`
	RevocationSMTRoot string `json:"revocationSmtRoot"`
	ReceiptToken      string `json:"receiptToken"`
	ExpiresAt         int64  `json:"expiresAt"`
	Consumed          bool   `json:"consumed"`
}

// GetPinnedProvenanceOwnerPub returns the pinned 66-hex BRC-100 Owner provenance public key for space/shard,
// or "" if none has been pinned yet.
func (s *Service) GetPinnedProvenanceOwnerPub(space string) string {
	if s == nil || s.db == nil {
		return ""
	}
	var raw string
	if !s.latestKeyedStateFrag(PoliciesShard, kindDoorOwnerPin, normDoorSpace(space), &raw) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

// ApplyILangPack compiles and installs one of the canonical embedded .ilang compliance modules
// ("soul_baseline", "overnight_autopilot", "web_chat_shield", "wallet_spend_guard") into the active PolicyDAG (and commits any L0
// Rules safety clauses to shard when shard is non-empty).
func (s *Service) ApplyILangPack(ctx context.Context, shard, packID string) (*ilangpack.PackSpec, *policy.PolicyDAG, error) {
	pack, err := ilangpack.GetPack(packID)
	if err != nil {
		return nil, nil, err
	}
	policyRules := append([]string(nil), pack.PolicyDAGRules...)
	dag, err := s.CommitPolicy(ctx, CommitPolicyInput{
		Name:  "default",
		Merge: true,
		Rules: policyRules,
	})
	if err != nil {
		return nil, nil, err
	}
	sh := strings.TrimSpace(shard)
	if sh != "" {
		if unit, cErr := ilangcore.CompileILangUnit(pack.ILangSource, ilangcore.CompileOptions{EmitLegacyToolAliases: true}); cErr == nil {
			s.recordShardILangBinding(sh, "pack_"+pack.ID+".ilang", pack.ILangSource, unit, 0)
		}
		if len(pack.LawBookRulesL0) > 0 && !s.HasAllShardRulesAtTier(ctx, sh, 0, pack.LawBookRulesL0) {
			_, rErr := s.CommitRules(ctx, CommitRulesInput{
				Shard: sh,
				Tier:  0,
				Rules: pack.LawBookRulesL0,
			})
			if rErr != nil {
				return nil, nil, rErr
			}
		}
	}
	return pack, dag, nil
}

// CompileILangForShard runs ilangpack.CompileAndValidate against shard's optional pinned BRC-100 Owner key.
func (s *Service) CompileILangForShard(shard, src string, tier int) (*ilangcore.CompiledUnit, error) {
	return ilangpack.CompileAndValidate(src, ilangcore.CompileOptions{
		Shard:                 shard,
		DefaultTier:           tier,
		PinnedOwnerPubHex:     s.GetPinnedProvenanceOwnerPub(shard),
		EmitLegacyToolAliases: true,
	})
}

// SyncSpaceILangInput carries raw Working Memory iLang/Markdown text + OwnerPubHex across the Glass Wall
// so the Rules verifies BRC-100 Owner ECDSA signatures itself (never trusting nektar-memory to pre-verify).
type SyncSpaceILangInput struct {
	Shard       string `json:"shard"`
	Space       string `json:"space"`
	Domain      string `json:"domain,omitempty"`
	Tier        int    `json:"tier,omitempty"`
	Path        string `json:"path,omitempty"`
	OwnerPubHex string `json:"ownerPubHex"`
	RawMarkdown string `json:"rawMarkdown"`
	Anchor      bool   `json:"anchor,omitempty"`
}

// SyncSpaceILangResult summarizes a zero-trust Space-to-Judge iLang compilation & commit.
type SyncSpaceILangResult struct {
	Shard                string   `json:"shard"`
	Space                string   `json:"space"`
	PinnedOwnerPubHex    string   `json:"pinnedOwnerPubHex"`
	Seq                  int64    `json:"seq,omitempty"`
	Epoch                uint64   `json:"epoch,omitempty"`
	ABoxRoot             string   `json:"aboxRoot,omitempty"`
	RulesRoot            string   `json:"rulesRoot,omitempty"`
	PolicyRoot           string   `json:"policyRoot,omitempty"`
	AnchorTxID           string   `json:"anchorTxid,omitempty"`
	AssertionsSynced     int      `json:"assertionsSynced"`
	RulesSynced          int      `json:"rulesSynced"`
	PoliciesSynced       int      `json:"policiesSynced"`
	ILangSourceSHA256    string   `json:"ilangSourceSha256"`
	ILangCompilerVersion string   `json:"ilangCompilerVersion"`
	ILangCompiledMGSHA   string   `json:"ilangCompiledMgSha256"`
	Warnings             []string `json:"warnings,omitempty"`
}

// SyncVerifiedSpaceILang enforces Trap 3:
//  1. Resolves/pins the Space's BRC-100 Owner public key (`ResolveOrPinDoorOwnerPub`, rejecting mismatches).
//  2. Compiles raw iLang declarations on the Rules with `RequireOwnerSigForL0: true` and `SkipImportedOrTentative: true`,
//     rejecting ANY unsigned or forged `::BOUNDARY`, `::EXCLUDE`, `::RULE`, or `::POLICY` block fail-closed!
//  3. Commits verified L0 PolicyDAG clauses, L0 Rules safety clauses, and non-quarantined assertions atomically.
func (s *Service) SyncVerifiedSpaceILang(ctx context.Context, in SyncSpaceILangInput, callerIsOperator bool) (*SyncSpaceILangResult, error) {
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = "default"
	}
	sp := strings.TrimSpace(in.Space)
	if sp == "" {
		sp = sh
	}
	pinnedPub, err := s.ResolveOrPinDoorOwnerPub(ctx, sp, in.OwnerPubHex, callerIsOperator)
	if err != nil {
		return nil, err
	}

	unit, cErr := ilangpack.CompileAndValidate(in.RawMarkdown, ilangcore.CompileOptions{
		Shard:                   sh,
		Space:                   sp,
		DefaultTier:             in.Tier,
		PinnedOwnerPubHex:       pinnedPub,
		RequireOwnerSigForL0:    true,
		SkipImportedOrTentative: true,
		EmitLegacyToolAliases:   true,
	})
	if cErr != nil {
		if strings.Contains(cErr.Error(), "BRC-100") || strings.Contains(cErr.Error(), "provenance") || strings.Contains(cErr.Error(), "unsigned") || strings.Contains(cErr.Error(), "quarantined") {
			return nil, fmt.Errorf("%w: %w", ErrProvenanceSignatureRequired, cErr)
		}
		return nil, cErr
	}

	s.recordShardILangBinding(sh, in.Path, in.RawMarkdown, unit, in.Tier)
	out := &SyncSpaceILangResult{
		Shard:                sh,
		Space:                sp,
		PinnedOwnerPubHex:    pinnedPub,
		AssertionsSynced:     len(unit.Assertions),
		RulesSynced:          len(unit.LawBookRulesL0) + len(unit.LawBookRulesTier),
		PoliciesSynced:       len(unit.PolicyDAGRules),
		ILangSourceSHA256:    unit.SourceSHA256,
		ILangCompilerVersion: unit.CompilerVersion,
		ILangCompiledMGSHA:   unit.CompiledMGSHA256,
		Warnings:             unit.Warnings,
	}

	if len(unit.PolicyDAGRules) > 0 {
		dag, pErr := s.CommitPolicy(ctx, CommitPolicyInput{
			Name:  "default",
			Merge: true,
			Rules: unit.PolicyDAGRules,
		})
		if pErr != nil {
			return nil, pErr
		}
		if dag != nil {
			out.PolicyRoot = dag.RootHex()
		}
	}
	if len(unit.GroundAtomsL0) > 0 {
		fRes, fErr := s.AssertFact(ctx, AssertFactInput{
			Shard:      sh,
			Domain:     in.Domain,
			Tier:       0,
			Path:       in.Path,
			Atoms:      unit.GroundAtomsL0,
			Annotation: fmt.Sprintf("verified_space=%s", sp),
		})
		if fErr != nil {
			return nil, fErr
		}
		out.Seq = fRes.Seq
		out.Epoch = fRes.Epoch
		out.ABoxRoot = fRes.ABoxRoot
	}
	if len(unit.Assertions) > 0 || len(unit.GroundAtomsTiered) > 0 {
		fRes, fErr := s.AssertFact(ctx, AssertFactInput{
			Shard:      sh,
			Domain:     in.Domain,
			Tier:       in.Tier,
			Path:       in.Path,
			Atoms:      unit.GroundAtomsTiered,
			Assertions: unit.Assertions,
			Annotation: fmt.Sprintf("verified_space=%s", sp),
			Anchor:     in.Anchor && len(unit.LawBookRulesL0) == 0 && len(unit.LawBookRulesTier) == 0,
		})
		if fErr != nil {
			return nil, fErr
		}
		out.Seq = fRes.Seq
		out.Epoch = fRes.Epoch
		out.ABoxRoot = fRes.ABoxRoot
		out.RulesRoot = fRes.RulesRoot
		out.AnchorTxID = fRes.AnchorTxID
	}
	if len(unit.LawBookRulesL0) > 0 {
		rRes, rErr := s.CommitRules(ctx, CommitRulesInput{
			Shard:  sh,
			Domain: in.Domain,
			Tier:   0,
			Path:   in.Path,
			Rules:  unit.LawBookRulesL0,
			Anchor: in.Anchor && len(unit.LawBookRulesTier) == 0,
		})
		if rErr != nil {
			return nil, rErr
		}
		out.RulesRoot = rRes.RulesRoot
		if rRes.AnchorTxID != "" {
			out.AnchorTxID = rRes.AnchorTxID
		}
	}
	if len(unit.LawBookRulesTier) > 0 {
		rRes, rErr := s.CommitRules(ctx, CommitRulesInput{
			Shard:  sh,
			Domain: in.Domain,
			Tier:   in.Tier,
			Path:   in.Path,
			Rules:  unit.LawBookRulesTier,
			Anchor: in.Anchor,
		})
		if rErr != nil {
			return nil, rErr
		}
		out.RulesRoot = rRes.RulesRoot
		if rRes.AnchorTxID != "" {
			out.AnchorTxID = rRes.AnchorTxID
		}
	}
	return out, nil
}

func ilangGrantKey(shard, actorPub, normQuery string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(shard)) + "\x00" + strings.ToLower(strings.TrimSpace(actorPub)) + "\x00" + strings.TrimSpace(normQuery)))
	return hex.EncodeToString(h[:16])
}

func computeILangPolicyCompositeDigest(polRoot, rulesRoot, revSMTRoot string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(polRoot) + "|" + strings.ToLower(rulesRoot) + "|" + strings.ToLower(revSMTRoot)))
	return hex.EncodeToString(sum[:])
}

func (s *Service) consumeApprovedILangJudgeGrant(
	shard, actorPub, normQuery, polRoot, rulesRoot, revSMTRoot string,
	nowUnix int64,
) (*ilangApprovedGrant, bool) {
	ilangGrantMu.Lock()
	defer ilangGrantMu.Unlock()

	key := ilangGrantKey(shard, actorPub, normQuery)
	var gr ilangApprovedGrant
	if !s.latestKeyedStateFrag(AccessLogShard, kindILangActiveGrant, key, &gr) {
		return nil, false
	}
	if gr.Consumed || nowUnix > gr.ExpiresAt {
		return nil, false
	}
	if gr.PolicyRoot != "" && polRoot != "" && !strings.EqualFold(gr.PolicyRoot, polRoot) {
		return nil, false
	}
	if gr.RulesRoot != "" && rulesRoot != "" && !strings.EqualFold(gr.RulesRoot, rulesRoot) {
		return nil, false
	}
	if gr.RevocationSMTRoot != "" && revSMTRoot != "" && !strings.EqualFold(gr.RevocationSMTRoot, revSMTRoot) {
		return nil, false
	}
	gr.Consumed = true
	if err := s.appendKeyedStateFrag(context.Background(), AccessLogShard, kindILangActiveGrant, key, gr); err != nil {
		return nil, false
	}
	return &gr, true
}

func (s *Service) holdOrReuseILangJudgeEscalation(
	payload ilangJudgeEscalationPayload,
) (*store.BRC181EscalationRecord, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	reqHash := hex.EncodeToString(sum[:])
	now := time.Now().Unix()

	if existing, lErr := s.db.ListBRC181Escalations("pending", "", 50); lErr == nil {
		for i := range existing {
			if existing[i].Kind == "ilang_judge" && strings.EqualFold(existing[i].RequestSHA256, reqHash) && existing[i].ExpiresAt > now {
				return &existing[i], nil
			}
		}
	}

	escKind := "ilang_" + strings.ToLower(strings.TrimSpace(payload.Mode))
	reason := strings.TrimSpace(payload.Reason)
	if reason == "" {
		reason = fmt.Sprintf("iLang v5.0 mode %s requires attended human confirmation before PROVEN release", payload.Mode)
	}
	rec := store.BRC181EscalationRecord{
		ID:               newEscalationID(),
		Kind:             "ilang_judge",
		Status:           "pending",
		OriginToken:      payload.ActorPubHex,
		Shard:            payload.Shard,
		EscalationKind:   escKind,
		EscalationReason: reason,
		DestSummary:      payload.QueryAtom,
		PolicyDigestHex:  computeILangPolicyCompositeDigest(payload.PolicyRoot, payload.RulesRoot, payload.RevocationSMTRoot),
		RequestSHA256:    reqHash,
		RequestJSON:      raw, // contains ZERO KeyRing GGM seeds!
		CreatedAt:        now,
		ExpiresAt:        now + defaultBRC181EscalationTTLSec,
	}
	if err := s.db.CreateBRC181Escalation(rec); err != nil {
		return nil, err
	}
	s.publishWalletEvent("brc181_escalation_created", map[string]any{
		"escalationId": rec.ID,
		"shard":        rec.Shard,
		"kind":         rec.EscalationKind,
		"queryAtom":    payload.QueryAtom,
	})
	return &rec, nil
}

func (s *Service) reenterILangJudgeEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	var payload ilangJudgeEscalationPayload
	if err := json.Unmarshal(rec.RequestJSON, &payload); err != nil {
		fail := protocol.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Held iLang Judgment", "Could not decode held iLang escalation payload.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", err.Error(), &fail, nil, nil)
	}

	curPolRoot := ""
	if dag := s.PolicyDAG(); dag != nil {
		curPolRoot = dag.RootHex()
	}
	curSMTRoot := s.RevocationSMTRoot()
	if payload.PolicyRoot != "" && curPolRoot != "" && !strings.EqualFold(payload.PolicyRoot, curPolRoot) {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_ESCALATION_POLICY_CHANGED",
			"mangle-policy-dag",
			"Blocked — PolicyDAG Changed While Waiting",
			"The active PolicyDAG changed while this iLang referral was waiting. The agent must submit a fresh request.",
		)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "PolicyDAG root drifted while pending", &fail, nil, nil)
	}
	if payload.RevocationSMTRoot != "" && curSMTRoot != "" && !strings.EqualFold(payload.RevocationSMTRoot, curSMTRoot) {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_ESCALATION_REVOCATION_DRIFTED",
			"revocation-smt",
			"Blocked — Revocation State Changed While Waiting",
			"The 256-bit Revocation SMT rotated while this iLang referral was waiting. The agent must submit a fresh request.",
		)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "RevocationSMTRoot drifted while pending", &fail, nil, nil)
	}

	adjRes, adjErr := s.Adjudicate(ctx, AdjudicateInput{
		Shard:                   payload.Shard,
		QueryAtom:               payload.QueryAtom,
		ProhibitionQueryAtom:    payload.ProhibitionQueryAtom,
		ContextAttrs:            payload.ContextAttrs,
		skipILangEscalationHold: true,
		approvedEscalationID:    rec.ID,
	})
	if adjErr != nil || adjRes == nil || adjRes.Verdict != protocol.VerdictProven {
		errStr := "re-adjudication did not derive PROVEN"
		if adjErr != nil {
			errStr = adjErr.Error()
		}
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_ILANG_RECHECK_NOT_PROVEN",
			"mangle-lawbook",
			"Blocked by Rules on Re-Check",
			fmt.Sprintf("Formal Rules re-check failed (%s).", errStr),
		)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", errStr, &fail, nil, nil)
	}
	if payload.RulesRoot != "" && adjRes.RulesRoot != "" && !strings.EqualFold(payload.RulesRoot, adjRes.RulesRoot) {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_ESCALATION_RULES_CHANGED",
			"mangle-lawbook",
			"Blocked — Rules Changed While Waiting",
			"The shard's TieredRulesDAG changed while this iLang referral was waiting. The agent must submit a fresh request.",
		)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "RulesRoot drifted while pending", &fail, nil, nil)
	}

	ilangGrantMu.Lock()
	grant := ilangApprovedGrant{
		EscalationID:      rec.ID,
		Shard:             payload.Shard,
		ActorPubHex:       payload.ActorPubHex,
		QueryAtom:         payload.QueryAtom,
		RulesRoot:         adjRes.RulesRoot,
		PolicyRoot:        curPolRoot,
		RevocationSMTRoot: curSMTRoot,
		ReceiptToken:      adjRes.ReceiptToken,
		ExpiresAt:         time.Now().Unix() + defaultILangGrantTTL,
		Consumed:          false,
	}
	_ = s.appendKeyedStateFrag(ctx, AccessLogShard, kindILangActiveGrant, ilangGrantKey(payload.Shard, payload.ActorPubHex, payload.QueryAtom), grant)
	ilangGrantMu.Unlock()

	return finalize("approved_executed", adjRes.ReceiptToken, "", nil, nil, nil)
}

func (s *Service) applyRuntimeChainContext(
	in AdjudicateInput,
	kr *lattice.KeyRing,
	snap *CompiledShardSnapshot,
	normQuery string,
	extraFacts []string,
	nowUnix int64,
) ilangpack.ChainEnrichResult {
	if s == nil || s.chainRuntime == nil {
		return ilangpack.ChainEnrichResult{PrimaryCtx: in.ContextAttrs, ExtraFacts: extraFacts}
	}
	s.hydrateRuntimeChainOnce(nowUnix)
	var polRules []string
	if dag := s.PolicyDAG(); dag != nil {
		polRules = dag.Rules()
	}
	var lawRules map[int][]string
	if snap != nil {
		lawRules = snap.RulesByTier
	}
	var balFn func() uint64
	if s.port != nil {
		balFn = s.port.BalanceSats
	}
	return s.chainRuntime.Enrich(ilangpack.ChainEnrichInput{
		ContextAttrs:       in.ContextAttrs,
		BoundHarness:       s.resolveBoundCallerHarness(in, kr),
		RequireExplicitKR:  in.RequireExplicitKeyRing,
		QueryAtom:          normQuery,
		ProhibitionAtom:    in.ProhibitionQueryAtom,
		QueryFacts:         extraFacts,
		PolicyRules:        polRules,
		LawRulesByTier:     lawRules,
		ActiveSubRules:     gatectx.BuildActiveSubRuleDefs(s.loadAllOwnerCustomRules()),
		UnattendedMode:     s.unattendedMode,
		AllowCallerQuorum:  !in.RequireExplicitKeyRing,
		EscalationApproved: in.approvedEscalationID != "",
		BalanceSats:        balFn,
		NowUnix:            nowUnix,
	}, extraFacts)
}

func (s *Service) resolveBoundCallerHarness(in AdjudicateInput, kr *lattice.KeyRing) string {
	if h := ilangpack.NormalizeAgentName(in.AuthenticatedDockClient); h != "" {
		return h
	}
	pub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex))
	if pub == "" && in.RequireExplicitKeyRing && kr != nil {
		pub = strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
	}
	if pub == "" || s == nil || s.db == nil {
		return ""
	}
	passes := s.replayAccessPasses("")
	for i := len(passes) - 1; i >= 0; i-- {
		rec := passes[i]
		if rec.Status == "revoked" || !strings.EqualFold(strings.TrimSpace(rec.RecipientPubHex), pub) {
			continue
		}
		if h := gatectx.ResolveHarnessFromPassMeta(rec.Harness, rec.Label, rec.RecipientHandle); h != "" {
			return h
		}
	}
	return ""
}

func (s *Service) hydrateRuntimeChainOnce(nowUnix int64) {
	if s == nil || s.chainRuntime == nil || s.db == nil {
		return
	}
	s.chainRuntime.HydrateOnce(func() map[string][]ilangpack.GateObservation {
		loaded := make(map[string][]ilangpack.GateObservation)
		s.replayStateFrags(AccessLogShard, kindGateChainObs, func(key string, payload json.RawMessage) {
			var list []ilangpack.GateObservation
			if key != "" && json.Unmarshal(payload, &list) == nil {
				loaded[key] = list
			}
		})
		return loaded
	}, nowUnix)
}

func (s *Service) recordRuntimeChainObservation(ctx context.Context, allowed bool, ctxAttrs map[string]string, nowUnix int64) {
	if s == nil || s.chainRuntime == nil {
		return
	}
	agentKey, list := s.chainRuntime.RecordGateObservationWithOutcome(ctxAttrs, nowUnix, !allowed)
	if agentKey != "" && len(list) > 0 && s.db != nil {
		_ = s.appendKeyedStateFrag(ctx, AccessLogShard, kindGateChainObs, agentKey, list)
	}
}
