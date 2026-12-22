package verifycore

import (
	"fmt"
	"strings"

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
			out.LatencyNote = "Locally signed only; awaiting 5-minute undo grace window and/or 20-second Hub timestamping batch (not yet settled on BSV)."
		}
	case "mempool_accepted":
		if out.LatencyNote == "" {
			out.LatencyNote = "Anchor transaction broadcast with verified input ancestry; awaiting BSV block confirmation."
		}
	}
}
