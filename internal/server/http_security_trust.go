package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

const maxAuditEntries = 60

// AccessAuditEntry records a recall, grounded-answer, or verification clearance & SPV decision.
type AccessAuditEntry struct {
	ID                string `json:"id"`
	At                int64  `json:"at"`
	Actor             string `json:"actor"`
	Action            string `json:"action"`
	Shard             string `json:"shard"`
	Seq               int64  `json:"seq,omitempty"`
	CallerClearance   int    `json:"callerClearance"`
	RequiredClearance int    `json:"requiredClearance"`
	Outcome           string `json:"outcome"`
	SPVVerified       bool   `json:"spvVerified"`
	Detail            string `json:"detail,omitempty"`
}

// KeyLifecycleEvent & KeyLifecycleState are replayed from signed __revocations__ fragments.
type KeyLifecycleEvent = judge.KeyLifecycleEvent
type KeyLifecycleState = judge.KeyLifecycleState

// TrustReportSummary powers the 4-point plain-English trust verdict in ReceiptXRay.
type TrustReportSummary struct {
	RFC9162LogSize           int64  `json:"rfc9162LogSize"`
	RFC9162Verified          bool   `json:"rfc9162Verified"`
	KeyEpoch                 uint64 `json:"keyEpoch"`
	KeyStatus                string `json:"keyStatus"`
	ActiveClaimsCount        int    `json:"activeClaimsCount"`
	SupersededClaimsCount    int    `json:"supersededClaimsCount"`
	ContradictedClaimsCount  int    `json:"contradictedClaimsCount"`
	ClearanceRequired        int    `json:"clearanceRequired"`
	ClearanceSatisfied       bool   `json:"clearanceSatisfied"`
	EnvelopeScheme           string `json:"envelopeScheme"`
	PremiseAncestorsVerified int    `json:"premiseAncestorsVerified"`
	ProofMode                string `json:"proofMode,omitempty"`
	AutomatonVerified        bool   `json:"automatonVerified,omitempty"`
	AutomatonState           string `json:"automatonState,omitempty"`
	VerifiedAsOfBlock        int64  `json:"verifiedAsOfBlock,omitempty"`
	CombinedPolicyHash       string `json:"combinedPolicyHash,omitempty"`
}

func (a *App) registerSecurityTrustRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/memories/{repo}/fragment/{seq}/claim", a.withAuth(http.HandlerFunc(a.handleFragmentClaimMutation)))
	mux.Handle("POST /v1/memories/{repo}/fragment/{seq}/scope", a.withOperatorAuth(http.HandlerFunc(a.handleFragmentScopeMutation)))
	mux.Handle("GET /v1/security/audit", a.withAuth(http.HandlerFunc(a.handleSecurityAudit)))
	mux.Handle("POST /v1/security/keys/rotate", a.withOperatorAuth(http.HandlerFunc(a.handleSecurityKeyRotate)))
	mux.Handle("POST /v1/security/keys/revoke", a.withOperatorAuth(http.HandlerFunc(a.handleSecurityKeyRevoke)))
}

func (a *App) buildKeyLifecycleState() KeyLifecycleState {
	if a == nil || a.mem == nil {
		return KeyLifecycleState{}
	}
	return a.mem.KeyLifecycleState()
}

func (a *App) rotateLatticeEpochs(ctx context.Context) uint64 {
	if a.mem == nil || a.mem.Lattice() == nil {
		return 0
	}
	var maxEpoch uint64
	shards, _ := a.mem.ListUserShards()
	if len(shards) == 0 {
		shards = []string{"default"}
	}
	for _, sh := range shards {
		if ctx.Err() != nil {
			break
		}
		if ep, err := a.mem.Lattice().RotateEpoch(sh); err == nil && ep > maxEpoch {
			maxEpoch = ep
		}
	}
	return maxEpoch
}

func (a *App) listAccessAudit(limit int) []AccessAuditEntry {
	if a == nil || a.mem == nil || a.mem.DB() == nil {
		return []AccessAuditEntry{}
	}
	frags, err := a.mem.DB().ListFragments(judge.AccessLogShard)
	if err != nil || len(frags) == 0 {
		return []AccessAuditEntry{}
	}
	out := make([]AccessAuditEntry, 0, len(frags))
	for i := len(frags) - 1; i >= 0 && (limit <= 0 || len(out) < limit); i-- {
		if frags[i].Forgotten || len(frags[i].Data) == 0 || !memengine.StrictStoredFragmentHDPValid(frags[i]) {
			continue
		}
		var p struct {
			Action         string `json:"action"`
			Shard          string `json:"shard"`
			Seq            int64  `json:"seq"`
			PrincipalID    string `json:"principalId"`
			PrincipalLevel int    `json:"principalLevel"`
			Allowed        bool   `json:"allowed"`
			TimestampNs    int64  `json:"timestampNs"`
		}
		if json.Unmarshal(frags[i].Data, &p) != nil || p.Action == "" {
			continue
		}
		outcome := "denied"
		if p.Allowed {
			outcome = "allowed"
		}
		out = append(out, AccessAuditEntry{
			ID:                fmt.Sprintf("%s#%d", judge.AccessLogShard, frags[i].Seq),
			At:                frags[i].CreatedAt,
			Actor:             p.PrincipalID,
			Action:            p.Action,
			Shard:             p.Shard,
			Seq:               p.Seq,
			CallerClearance:   p.PrincipalLevel,
			Outcome:           outcome,
		})
	}
	return out
}

func (a *App) handleSecurityAudit(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"accessAudit":  a.listAccessAudit(maxAuditEntries),
		"keyLifecycle": a.buildKeyLifecycleState(),
	})
}

func (a *App) handleSecurityKeyRotate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		reason = "Scheduled operator rotation"
	}
	rotEp := a.rotateLatticeEpochs(r.Context())
	st, err := a.mem.RecordKeyLifecycleMutation(r.Context(), "rotated", 0, rotEp, reason)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "keyLifecycle": st})
}

func (a *App) handleSecurityKeyRevoke(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Epoch  uint64 `json:"epoch"`
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		reason = "Operator emergency revocation"
	}
	rotEp := a.rotateLatticeEpochs(r.Context())
	st, err := a.mem.RecordKeyLifecycleMutation(r.Context(), "revoked", body.Epoch, rotEp, reason)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "keyLifecycle": st})
}

func (a *App) handleFragmentClaimMutation(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	seq, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("seq")), 10, 64)
	if repo == "" || err != nil || seq <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid memory repo and seq are required"})
		return
	}
	var body struct {
		ClaimIndex      int    `json:"claimIndex"`
		Action          string `json:"action"`
		ReplacementText string `json:"replacementText"`
		Reason          string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.ClaimIndex < 0 || body.ClaimIndex >= core.MaxClaimsPerFragment {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid claimIndex is required"})
		return
	}

	cc := CallerContextFor(r.Context(), policy.Principal{})
	action := strings.ToLower(strings.TrimSpace(body.Action))
	if action == "" {
		action = "supersede"
	}
	claimIdx := body.ClaimIndex

	in := judge.RememberInput{
		Shard:       repo,
		TargetClaim: &claimIdx,
	}
	if cc.FromHTTP {
		p := cc.Principal
		in.Principal = &p
	}

	switch action {
	case "contradict":
		reason := strings.TrimSpace(body.Reason)
		if reason == "" {
			reason = fmt.Sprintf("Contradicted claim #%d of %s#%d", claimIdx+1, repo, seq)
		}
		in.Text = reason
		in.TargetClaim = nil
		in.Refines = []core.RefinementEdge{{
			TargetShard: repo,
			TargetSeq:   seq,
			TargetClaim: &claimIdx,
			Kind:        core.RefinementContradicts,
			Reason:      reason,
		}}
		in.CommitMessage = fmt.Sprintf("contradict claim #%d", claimIdx+1)
	default:
		nextText := strings.TrimSpace(body.ReplacementText)
		if nextText == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "replacementText is required to supersede a claim"})
			return
		}
		in.Text = nextText
		in.Supersedes = seq
		in.CommitMessage = fmt.Sprintf("supersede claim #%d", claimIdx+1)
	}

	res, err := a.mem.Remember(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"fragment": res,
	})
}

func (a *App) handleFragmentScopeMutation(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.PathValue("repo"))
	seq, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("seq")), 10, 64)
	if repo == "" || err != nil || seq <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid memory repo and seq are required"})
		return
	}
	var body struct {
		Level *int `json:"level"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || body.Level == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "level (0, 25, or 80) is required"})
		return
	}
	res, err := a.mem.ReclassifyFragmentOperator(r.Context(), repo, seq, *body.Level)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"fragment": res,
	})
}

type receiptClaimTally struct {
	active       int
	superseded   int
	contradicted int
	maxLevel     int
	scheme       string
}

func (a *App) tallyReceiptClaimValidity(ver *judge.ReceiptVerification) receiptClaimTally {
	t := receiptClaimTally{scheme: "plaintext-spv"}
	if a.mem == nil || a.mem.DB() == nil || ver == nil || ver.Receipt == nil {
		return t
	}
	for _, ref := range ver.Receipt.FragmentRefs {
		frag, err := a.mem.DB().GetFragment(ref.Shard, ref.Seq)
		if err != nil {
			continue
		}
		if frag.Level > t.maxLevel {
			t.maxLevel = frag.Level
		}
		if frag.LatticeEpoch > 0 || frag.BorgGroup != "" {
			t.scheme = "clka-v3-ecdh"
		}
		val := a.mem.EvaluateFragmentValidity(ref.Shard, ref.Seq)
		if ref.Claim.HasIndex() && val.IsClaimInvalid(ref.Claim.Index()) {
			if _, isContra := val.ClaimContradictedBy[ref.Claim.Index()]; isContra || val.FragmentContradicted != "" {
				t.contradicted++
			} else {
				t.superseded++
			}
			continue
		}
		if !ref.Claim.HasIndex() && val.FragmentInvalid() {
			if val.FragmentContradicted != "" {
				t.contradicted++
			} else {
				t.superseded++
			}
			continue
		}
		t.active++
	}
	return t
}

func (a *App) buildReceiptTrustReport(ver *judge.ReceiptVerification, asOfBlock int64) *TrustReportSummary {
	if ver == nil {
		return nil
	}
	kl := a.buildKeyLifecycleState()
	polHash := ""
	if a.mem != nil {
		polHash = a.mem.CombinedPolicyCommitmentHash()
	}
	var logSize int64
	if a.mem != nil && a.mem.DB() != nil {
		if total, _, err := a.mem.DB().CountFragments(); err == nil {
			logSize = int64(total)
		}
	}
	tally := a.tallyReceiptClaimValidity(ver)
	keyStatus := "valid"
	if !ver.OK {
		keyStatus = "invalid"
	} else if len(kl.RevokedEpochs) > 0 && slices.Contains(kl.RevokedEpochs, kl.ActiveEpoch) {
		keyStatus = "revoked"
	}
	autoState := "q_accept"
	if !ver.OK {
		autoState = "q_reject"
	}
	proofMode := "exact"
	if ver.Receipt != nil && len(ver.Receipt.Derivations) > 0 {
		proofMode = "derivation"
	}
	clearanceFailed := !ver.OK && strings.Contains(strings.ToLower(ver.Reason), "clearance")
	return &TrustReportSummary{
		RFC9162LogSize:           logSize,
		RFC9162Verified:          ver.OK,
		KeyEpoch:                 kl.ActiveEpoch,
		KeyStatus:                keyStatus,
		ActiveClaimsCount:        tally.active,
		SupersededClaimsCount:    tally.superseded,
		ContradictedClaimsCount:  tally.contradicted,
		ClearanceRequired:        tally.maxLevel,
		ClearanceSatisfied:       !clearanceFailed,
		EnvelopeScheme:           tally.scheme,
		PremiseAncestorsVerified: ver.CitationsChecked,
		ProofMode:                proofMode,
		AutomatonVerified:        ver.OK,
		AutomatonState:           autoState,
		VerifiedAsOfBlock:        asOfBlock,
		CombinedPolicyHash:       polHash,
	}
}

func (a *App) buildBundleTrustReport(bundle *judge.AuditBundle, ver *judge.AuditBundleVerification) *TrustReportSummary {
	if bundle == nil || ver == nil {
		return nil
	}
	kl := a.buildKeyLifecycleState()
	polHash := ""
	if a.mem != nil {
		polHash = a.mem.CombinedPolicyCommitmentHash()
	}
	scheme := "plaintext-spv"
	for _, ev := range bundle.Citations {
		if ev.CiphertextSHA256 != "" {
			scheme = "clka-v3-ecdh"
			break
		}
	}
	keyStatus := "valid"
	autoState := "q_accept"
	if !ver.OK {
		keyStatus = "invalid"
		autoState = "q_reject"
	}
	clearanceFailed := !ver.OK && strings.Contains(strings.ToLower(ver.Reason), "clearance")
	return &TrustReportSummary{
		RFC9162LogSize:           int64(len(bundle.Citations)),
		RFC9162Verified:          ver.OK,
		KeyEpoch:                 kl.ActiveEpoch,
		KeyStatus:                keyStatus,
		ActiveClaimsCount:        ver.CitationsVerified,
		SupersededClaimsCount:    0,
		ContradictedClaimsCount:  0,
		ClearanceRequired:        0,
		ClearanceSatisfied:       !clearanceFailed,
		EnvelopeScheme:           scheme,
		PremiseAncestorsVerified: ver.PremiseAncestorsVerified,
		ProofMode:                "exact",
		AutomatonVerified:        ver.OK,
		AutomatonState:           autoState,
		CombinedPolicyHash:       polHash,
	}
}
