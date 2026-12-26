package verifycore

import (
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
)

// TransparencyVerification reports the Stock-Scam non-omission & non-equivocation status
// (arXiv:2507.08844v1 §3.1) for a verified AdjudicationTransition.
type TransparencyVerification struct {
	Status              string `json:"status"` // "verified_sequenced" | "partial_disclosure_gap" | "unsequenced_legacy"
	IssuerSeq           uint64 `json:"issuerSeq,omitempty"`
	IssuerLogRoot       string `json:"issuerLogRoot,omitempty"`
	KnownHeadSeq        uint64 `json:"knownHeadSeq,omitempty"`
	UndisclosedVerdicts uint64 `json:"undisclosedVerdicts,omitempty"`
	Warning             string `json:"warning,omitempty"`
}

func verifyAdjudicationIssuerTransparency(
	adj *protocol.AdjudicationTransition,
	opts AuditVerifyOptions,
	out *AuditBundleVerification,
) error {
	if adj == nil || out == nil {
		return nil
	}
	if adj.IssuerSeq == 0 {
		out.Transparency = &TransparencyVerification{
			Status: "unsequenced_legacy",
		}
		return nil
	}
	if len(opts.KnownIssuerLogRoots) > 0 {
		if pinned, ok := opts.KnownIssuerLogRoots[adj.IssuerSeq]; ok && strings.TrimSpace(pinned) != "" {
			if !strings.EqualFold(strings.TrimSpace(pinned), strings.TrimSpace(adj.IssuerLogRoot)) {
				return fmt.Errorf(
					"AuditBundle issuerSeq %d split-view equivocation detected: transition issuerLogRoot %s != known %s",
					adj.IssuerSeq, adj.IssuerLogRoot, pinned,
				)
			}
		}
	}
	tv := &TransparencyVerification{
		Status:        "verified_sequenced",
		IssuerSeq:     adj.IssuerSeq,
		IssuerLogRoot: adj.IssuerLogRoot,
		KnownHeadSeq:  opts.KnownIssuerHeadSeq,
	}
	if opts.KnownIssuerHeadSeq > adj.IssuerSeq {
		gap := opts.KnownIssuerHeadSeq - adj.IssuerSeq
		tv.Status = "partial_disclosure_gap"
		tv.UndisclosedVerdicts = gap
		tv.Warning = fmt.Sprintf(
			"Selective disclosure notice: verdict #%d of %d total signed by this identity (%d newer verdict(s) not disclosed).",
			adj.IssuerSeq, opts.KnownIssuerHeadSeq, gap,
		)
	}
	out.Transparency = tv
	return nil
}

func mergeChainIssuerRoots(chain []protocol.AdjudicationTransition, known map[uint64]string) (map[uint64]string, uint64, error) {
	roots := make(map[uint64]string, len(known)+len(chain))
	for k, v := range known {
		roots[k] = v
	}
	var maxSeq uint64
	for _, ct := range chain {
		if ct.IssuerSeq > maxSeq {
			maxSeq = ct.IssuerSeq
		}
		if ct.IssuerSeq == 0 || strings.TrimSpace(ct.IssuerLogRoot) == "" {
			continue
		}
		if prev, ok := roots[ct.IssuerSeq]; ok && !strings.EqualFold(prev, ct.IssuerLogRoot) {
			return nil, 0, fmt.Errorf("AuditBundle AdjudicationChain split-view equivocation at issuerSeq %d", ct.IssuerSeq)
		}
		roots[ct.IssuerSeq] = ct.IssuerLogRoot
	}
	return roots, maxSeq, nil
}

func verifyAdjudicationIssuerTransparencyWithChain(
	adj *protocol.AdjudicationTransition,
	chain []protocol.AdjudicationTransition,
	opts AuditVerifyOptions,
	out *AuditBundleVerification,
) error {
	transOpts := opts
	if len(chain) > 0 {
		roots, maxSeq, err := mergeChainIssuerRoots(chain, transOpts.KnownIssuerLogRoots)
		if err != nil {
			return err
		}
		if maxSeq > transOpts.KnownIssuerHeadSeq {
			transOpts.KnownIssuerHeadSeq = maxSeq
		}
		transOpts.KnownIssuerLogRoots = roots
	}
	return verifyAdjudicationIssuerTransparency(adj, transOpts, out)
}
