package verifycore

import (
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

// populateAuditBundleTimeBounds extracts signed NotBefore lower time bounds from citation Provenance
// and settled BSV block heights from citation Proofs, failing closed if NotBeforeHeight > BlockHeight.
func populateAuditBundleTimeBounds(bundle *AuditBundle, out *AuditBundleVerification) error {
	if bundle == nil || out == nil {
		return nil
	}
	for key, ev := range bundle.Citations {
		var bh int64
		if ev.Proof != nil && len(ev.Proof.AnchorBEEF) > 0 {
			bh = ExtractBlockHeightFromBEEF(ev.Proof.AnchorBEEF)
		}
		if bh > out.AnchoredMaxHeight {
			out.AnchoredMaxHeight = bh
		}
		if len(ev.Provenance) == 0 {
			continue
		}
		prov, err := core.ParseProvenance(ev.Provenance)
		if err != nil || prov.NotBeforeHeight == 0 {
			continue
		}
		if out.NotBeforeMinHeight == 0 || prov.NotBeforeHeight < out.NotBeforeMinHeight {
			out.NotBeforeMinHeight = prov.NotBeforeHeight
		}
		if bh > 0 && int64(prov.NotBeforeHeight) > bh {
			return fmt.Errorf("impossible time bound: citation %s references block #%d after anchor block #%d", key, prov.NotBeforeHeight, bh)
		}
	}
	if bundle.ConsensusHeight > out.AnchoredMaxHeight {
		out.AnchoredMaxHeight = bundle.ConsensusHeight
	}
	return nil
}

// applyAuditBundleFinalityHonesty populates LatencyNote for pending/unsettled verdicts and maps
// PoW header mismatches onto explicit `reorged_orphaned` finality + REFUSED-REORGED-BRANCH.
func applyAuditBundleFinalityHonesty(out *AuditBundleVerification) {
	if out == nil {
		return
	}
	if !out.OK {
		low := strings.ToLower(out.Reason)
		if out.RefusalCode == RefusalReorgedBranch ||
			strings.Contains(low, "pow header") ||
			strings.Contains(low, "orphaned") ||
			strings.Contains(low, "reorg") ||
			strings.Contains(low, "invalid merkle root") {
			out.Finality = "reorged_orphaned"
			out.RefusalCode = RefusalReorgedBranch
		}
		return
	}
	switch out.Finality {
	case "local_signed":
		if out.LatencyNote == "" {
			out.LatencyNote = "Locally signed only; awaiting 5-minute undo grace window and/or 20-second Hub Clock Anchoring batch (not yet settled on BSV)."
		}
	case "mempool_accepted":
		if out.LatencyNote == "" {
			out.LatencyNote = "Anchor transaction broadcast with verified input ancestry; awaiting BSV block confirmation."
		}
	}
	if out.UnspentCheckNote == "" && !out.OutpointUnspentChecked &&
		(out.AnchoredMaxHeight > 0 || out.CitationsMined > 0 || out.CitationsBroadcast > 0 || out.Finality == "block_settled") {
		out.UnspentCheckNote = "UNCHECKED_UTXO_SPENT_OFFLINE: offline SPV proves block inclusion, never unspent UTXO state (Paper Limit #6); check live revocation with 'nektar verify --check-retracted'."
	}
}

func verifyOfflineAnchorAgeWindow(bundle *AuditBundle, opts AuditVerifyOptions) error {
	if bundle == nil || opts.MaxOfflineAnchorAgeSec <= 0 || opts.Tracker != nil {
		return nil
	}
	if bundle.ConsensusTimeMS <= 0 {
		return fmt.Errorf("offline anchor missing consensusTimeMs while maxOfflineAnchorAgeSec=%d is enforced (Paper Limit #6)", opts.MaxOfflineAnchorAgeSec)
	}
	nowU := opts.NowUnix
	if nowU <= 0 {
		nowU = time.Now().Unix()
	}
	age := nowU - bundle.ConsensusTimeMS/1000
	if age < -300 {
		return fmt.Errorf("offline anchor consensusTimeMs is %ds in the future beyond 300s skew (Paper Limit #6)", -age)
	}
	if age > opts.MaxOfflineAnchorAgeSec {
		return fmt.Errorf("offline anchor age %ds exceeds maxOfflineAnchorAgeSec %ds (Paper Limit #6)", age, opts.MaxOfflineAnchorAgeSec)
	}
	return nil
}
