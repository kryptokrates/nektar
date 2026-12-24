package verifycore

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

// verifyAuditBundleOutputDAG enforces Paper §18.1–§18.5 on CompiledOutput.OutputDAG AFTER
// SealedDerivations have been unlocked and all AuditBundle citations/derivations verified:
//   - Canonical node, edge, ruleHash, and DerivationDigest parity against the verified DerivationStep.
//   - Mandatory timestamped terminal ECDSA signature pinned to bundle.Receipt.IssuerPub.
//   - Merkle-verified lineage binding: every committed edb_fact (seq > 0) matches the HDP of a
//     verified entry in bundle.Citations (anchored under Root_G).
func verifyAuditBundleOutputDAG(bundle *AuditBundle, rcp *reasoning.Receipt) error {
	if bundle == nil || bundle.CompiledOutput == nil || bundle.CompiledOutput.OutputDAG == nil {
		return nil
	}
	var step *reasoning.DerivationStep
	if rcp != nil && len(rcp.Derivations) > 0 {
		step = &rcp.Derivations[0]
	}
	if err := render.VerifyOutputDAGWithSigner(
		bundle.CompiledOutput.OutputDAG,
		step,
		bundle.CompiledOutput.OutputDigest,
		bundle.Receipt.IssuerPub,
	); err != nil {
		return fmt.Errorf("AuditBundle OutputDAG (§18) verification failed: %w", err)
	}
	return verifyOutputDAGCitationsLineage(bundle.CompiledOutput.OutputDAG, bundle.Citations)
}

func verifyOutputDAGCitationsLineage(dag *render.OutputDAG, citations map[string]AuditFragmentEvidence) error {
	if dag == nil {
		return nil
	}
	for _, n := range dag.Nodes {
		if n.Kind != "edb_fact" {
			continue
		}
		ref := strings.TrimSpace(n.FactRef)
		if ref == "" {
			return fmt.Errorf("AuditBundle OutputDAG edb_fact %s missing factRef (§18.2)", n.ID)
		}
		seq, okSeq := parseFactRefSeq(ref)
		if !okSeq || seq <= 0 {
			// Ephemeral caller inputs (input_*/req_*/case_*) and consensus clock facts use seq=0;
			// their deterministic SHA-256 commitments are already checked by canonical step equality
			// and PredicatePartitionProofs / ConsensusHeaderHex.
			continue
		}
		cit, ok := citations[ref]
		if !ok {
			return fmt.Errorf("AuditBundle OutputDAG edb_fact %s references unverified citation %s (§18.2)", n.ID, ref)
		}
		if !strings.EqualFold(strings.TrimSpace(n.CommitmentHex), strings.TrimSpace(cit.HDP)) {
			return fmt.Errorf("AuditBundle OutputDAG edb_fact %s commitmentHex mismatches verified citation %s HDP (§18.2)", n.ID, ref)
		}
	}
	return nil
}

func parseFactRefSeq(ref string) (int64, bool) {
	idx := strings.LastIndexByte(ref, '#')
	if idx <= 0 || idx >= len(ref)-1 {
		return 0, false
	}
	seq, err := strconv.ParseInt(ref[idx+1:], 10, 64)
	if err != nil {
		return 0, false
	}
	return seq, true
}

func buildPremiseAncestryAdj(allNodes map[string]AuditFragmentEvidence) (map[string][]string, error) {
	adj := make(map[string][]string, len(allNodes))
	for k, ev := range allNodes {
		if len(ev.Provenance) == 0 {
			continue
		}
		prov, err := core.ParseProvenance(ev.Provenance)
		if err != nil {
			return nil, fmt.Errorf("node %s invalid provenance: %w", k, err)
		}
		for _, e := range prov.Refines {
			if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts || e.TargetSeq <= 0 {
				continue
			}
			tShard := strings.TrimSpace(e.TargetShard)
			if tShard == "" {
				tShard = ev.Shard
			}
			if IsSystemShard(tShard) {
				continue
			}
			tKey := fmt.Sprintf("%s#%d", tShard, e.TargetSeq)
			if _, ok := allNodes[tKey]; ok {
				adj[k] = append(adj[k], tKey)
			}
		}
	}
	return adj, nil
}

// verifyPremiseAncestryAcyclic enforces §18.3 cycle prohibition over committed Refines/DerivedFrom
// edges across all citation and premise-ancestor nodes, even on unanchored drafts without block timestamps.
func verifyPremiseAncestryAcyclic(allNodes map[string]AuditFragmentEvidence) error {
	adj, err := buildPremiseAncestryAdj(allNodes)
	if err != nil {
		return err
	}
	color := make(map[string]int, len(allNodes))
	var dfs func(u string) error
	dfs = func(u string) error {
		color[u] = 1
		for _, nxt := range adj[u] {
			if color[nxt] == 1 {
				return fmt.Errorf("premise ancestry cycle detected at %s -> %s (§18.3)", u, nxt)
			}
			if color[nxt] == 0 {
				if err := dfs(nxt); err != nil {
					return err
				}
			}
		}
		color[u] = 2
		return nil
	}
	for k := range allNodes {
		if color[k] == 0 {
			if err := dfs(k); err != nil {
				return err
			}
		}
	}
	return nil
}
