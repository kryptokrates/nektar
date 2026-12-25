package judge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"

	"github.com/kryptokrates/nektar-core/protocol"
)

func computeAdjudicationOutputDigest(verdict protocol.AdjudicationVerdict, queryAtom, derivDigest string, compiled *render.CompiledOutput) string {
	compiledDigest := ""
	if compiled != nil {
		compiledDigest = compiled.OutputDigest
	}
	return core.ToHex(core.DSHA256(core.Concat([]byte("nektar:adj-out:v2"), core.Field([]byte(verdict)), core.Field([]byte(queryAtom)), core.Field([]byte(derivDigest)), core.Field([]byte(compiledDigest)))))
}

// compileSignedAdjudicationOutput builds and signs the §18 CompiledOutput + OutputDAG on every
// unredacted PROVEN or formal DENIED adjudication carrying a DerivationStep (fails closed on signing errors).
func (s *Service) compileSignedAdjudicationOutput(ctx context.Context, f adjFinalizeInput, tsMS int64) ([]protocol.CanonicalAssertion, *render.CompiledOutput, bool, error) {
	provenAssertions := collectUnlockedProvenAssertionsWithSnapshot(f.snap, f.factRecs, f.kr, f.manifests, f.finalStep, f.in.MaxDisclosedTier)
	redactDeriv := f.in.MaxDisclosedTier != nil && f.derivedTier > *f.in.MaxDisclosedTier && f.finalStep != nil
	if redactDeriv || f.finalStep == nil || (f.verdict != protocol.VerdictProven && f.verdict != protocol.VerdictDenied) {
		return provenAssertions, nil, redactDeriv, nil
	}
	plan := f.in.PresentationPlan
	if f.verdict == protocol.VerdictDenied {
		plan = nil // Never apply untrusted presentation plans to a formal prohibition.
		provenAssertions = nil
		if lifted, okLift := render.GroundAtomToAssertionWithModality(f.finalStep.DerivedAtom, f.shard, "prohibition"); okLift {
			provenAssertions = []protocol.CanonicalAssertion{lifted}
		}
	} else if len(provenAssertions) == 0 {
		if lifted, okLift := render.GroundAtomToAssertion(f.finalStep.DerivedAtom, f.shard); okLift {
			provenAssertions = []protocol.CanonicalAssertion{lifted}
		}
	}
	if len(provenAssertions) == 0 {
		return provenAssertions, nil, redactDeriv, nil
	}
	out := render.CompilePresentation(provenAssertions, plan, nil, f.clk.timeMS)
	outDAG, err := render.BuildOutputDAG(f.finalStep, f.derivDigest)
	if err != nil {
		return nil, nil, redactDeriv, fmt.Errorf("judge: build §18 OutputDAG: %w", err)
	}
	if outDAG != nil {
		outDAG.TimestampMS = tsMS
		out.OutputDAG = outDAG
		out.OutputDigest = render.ComputeCompiledOutputDigest(out)
		signFn := func(digest32 []byte) ([]byte, error) { return s.port.SignDigest(ctx, digest32) }
		if err := render.SignOutputDAG(out.OutputDAG, out.OutputDigest, tsMS, f.issuerPubHex, signFn); err != nil {
			return nil, nil, redactDeriv, fmt.Errorf("judge: sign §18 OutputDAG: %w", err)
		}
	}
	return provenAssertions, &out, redactDeriv, nil
}

// SignOutputDAG signs a §18 OutputDAG using the node's active signing key.
func (s *Service) SignOutputDAG(ctx context.Context, dag *render.OutputDAG, outputDigest string, tsMS int64) error {
	if s == nil || s.port == nil {
		return errors.New("judge: signing port unavailable for OutputDAG")
	}
	pub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return fmt.Errorf("judge: load signing key for OutputDAG: %w", err)
	}
	if pub == nil {
		return errors.New("judge: nil signing public key for OutputDAG")
	}
	return render.SignOutputDAG(dag, outputDigest, tsMS, hex.EncodeToString(pub.Compressed()), func(d []byte) ([]byte, error) { return s.port.SignDigest(ctx, d) })
}

func (s *Service) prepareAdjudicationS16Commitments(f adjFinalizeInput) ([]protocol.CausalLink, string, error) {
	return reasoning.BuildAdjudicationCausalCommitments(
		f.verdict, f.normQuery, f.in.CausalParentDecisions, f.in.Delegations, f.finalStep,
		func(ref reasoning.FragmentRef) []core.RefinementEdge {
			if f.snap != nil && ref.Shard == f.snap.Shard && f.snap.RefinesBySeq != nil {
				return f.snap.RefinesBySeq[ref.Seq]
			}
			return s.loadFragmentRefines(ref.Shard, ref.Seq)
		},
	)
}

func (s *Service) appendAdjudicationTransition(
	ctx context.Context,
	shard string,
	tr protocol.AdjudicationTransition,
	baseCausalLinks []protocol.CausalLink,
	issuerPubHex string,
) (protocol.AdjudicationTransition, []protocol.CausalLink, error) {
	unlock := s.lockShard(shard)
	defer unlock()

	s.issuerLogMu.Lock()
	defer s.issuerLogMu.Unlock()
	s.ensureIssuerHeadLoadedLocked()

	var finalized protocol.AdjudicationTransition
	var finalLinks []protocol.CausalLink
	var pendingHead IssuerTransparencyHead
	_, err := s.db.AppendAdjudicationTransitionWithKV(shard, func(nextSeq uint64, prevPostStateRoot string) (store.AdjudicationTransitionRow, error) {
		cand := tr
		cand.Seq = nextSeq
		links := make([]protocol.CausalLink, 0, len(baseCausalLinks)+1)
		if nextSeq == 1 || strings.TrimSpace(prevPostStateRoot) == "" {
			cand.PreStateRoot = strings.Repeat("0", 64)
		} else {
			prevRoot := strings.ToLower(strings.TrimSpace(prevPostStateRoot))
			cand.PreStateRoot = prevRoot
			dup := false
			for _, cl := range baseCausalLinks {
				if cl.Role == protocol.CausalRolePriorDecision && strings.EqualFold(cl.DecisionHash, prevRoot) {
					dup = true
					break
				}
			}
			if !dup {
				links = append(links, protocol.CausalLink{
					DecisionHash: prevRoot,
					Role:         protocol.CausalRolePriorDecision,
				})
			}
		}
		links = append(links, baseCausalLinks...)
		cDig, cErr := protocol.ComputeCausalLinksDigest(links)
		if cErr != nil {
			return store.AdjudicationTransitionRow{}, cErr
		}
		cand.CausalLinksDigest = cDig
		nh, tErr := s.computeNextIssuerTransparencyLocked(&cand)
		if tErr != nil {
			return store.AdjudicationTransitionRow{}, tErr
		}
		pendingHead = nh
		fin, fErr := protocol.FinalizeAdjudicationTransition(cand, issuerPubHex, func(digest32 []byte) ([]byte, error) {
			return s.port.SignDigest(ctx, digest32)
		})
		if fErr != nil {
			return store.AdjudicationTransitionRow{}, fErr
		}
		rawJSON, mErr := json.Marshal(fin)
		if mErr != nil {
			return store.AdjudicationTransitionRow{}, mErr
		}
		finalized = fin
		finalLinks = links
		return store.AdjudicationTransitionRow{
			Shard:             shard,
			Seq:               fin.Seq,
			ID:                fin.ID,
			PostStateRoot:     fin.PostStateRoot,
			RevocationSMTRoot: fin.RevocationSMTRoot,
			BodyJSON:          rawJSON,
			CreatedAt:         fin.TimestampMS / 1000,
		}, nil
	}, func() (string, string) {
		raw, _ := json.Marshal(pendingHead)
		return kvIssuerTransparencyHead, string(raw)
	})
	if err != nil {
		return protocol.AdjudicationTransition{}, nil, fmt.Errorf("memory: persist adjudication transition: %w", err)
	}
	s.issuerHead = pendingHead
	s.adjChainMu.Lock()
	if existing, ok := s.adjChainCache[shard]; ok && uint64(len(existing))+1 == finalized.Seq {
		s.adjChainCache[shard] = append(existing, finalized)
	} else {
		delete(s.adjChainCache, shard)
	}
	s.adjChainMu.Unlock()
	return finalized, finalLinks, nil
}

type adjReceiptSpec struct {
	queryAtom     string
	verdict       protocol.AdjudicationVerdict
	step          *reasoning.DerivationStep
	redactDeriv   bool
	rulesRoot     string
	polRoot       string
	issuerPubHex  string
	delegations   []reasoning.Delegation
	zeroRetention bool
}

// PaidMeterAuditRecord is the privacy-preserving hash-only metering record written by Providers
// under Zero-Retention Paid Mode (ZERO plaintext QueryAtom or QueryFacts persisted in Provider SQLite).
type PaidMeterAuditRecord struct {
	Shard            string                       `json:"shard"`
	TransitionID     string                       `json:"transitionId"`
	Verdict          protocol.AdjudicationVerdict `json:"verdict"`
	QueryAtomSHA256  string                       `json:"queryAtomSha256"`
	QueryFactsSHA256 string                       `json:"queryFactsSha256,omitempty"`
	ABoxRoot         string                       `json:"aboxRoot"`
	RulesRoot        string                       `json:"rulesRoot"`
	PaidTxID         string                       `json:"paidTxid,omitempty"`
	PaidSats         uint64                       `json:"paidSats,omitempty"`
	TimestampMS      int64                        `json:"timestampMs"`
}

const (
	kindPaidMeterAudit  = "paid-meter-audit"
	maxPaidMeterRecords = 2048
)

func (s *Service) recordPaidMeterAudit(shard, normQuery string, queryFacts []string, tr protocol.AdjudicationTransition, paidTxID string, paidSats uint64) {
	if s == nil || s.db == nil {
		return
	}
	factsHash := ""
	if len(queryFacts) > 0 {
		if raw, err := core.CanonicalJSON(queryFacts); err == nil {
			factsHash = core.ToHex(core.SHA256(raw))
		}
	}
	rec := PaidMeterAuditRecord{
		Shard:            shard,
		TransitionID:     tr.ID,
		Verdict:          tr.Verdict,
		QueryAtomSHA256:  core.ToHex(core.SHA256([]byte(normQuery))),
		QueryFactsSHA256: factsHash,
		ABoxRoot:         tr.ABoxRoot,
		RulesRoot:        tr.RulesRoot,
		PaidTxID:         paidTxID,
		PaidSats:         paidSats,
		TimestampMS:      tr.TimestampMS,
	}
	_ = s.appendKeyedStateFrag(context.Background(), AccessLogShard, kindPaidMeterAudit, tr.ID, rec)
}

// ListPaidMeterAuditRecords replays hash-only metering records from __access__ fragments.
func (s *Service) ListPaidMeterAuditRecords() []PaidMeterAuditRecord {
	var list []PaidMeterAuditRecord
	s.replayStateFrags(AccessLogShard, kindPaidMeterAudit, func(_ string, payload json.RawMessage) {
		var rec PaidMeterAuditRecord
		if json.Unmarshal(payload, &rec) == nil {
			list = append(list, rec)
		}
	})
	if len(list) > maxPaidMeterRecords {
		list = list[len(list)-maxPaidMeterRecords:]
	}
	return list
}

func (s *Service) signDetachedAdjudicationReceipt(ctx context.Context, rcp *reasoning.Receipt) (string, error) {
	if err := reasoning.VerifyDelegations(*rcp); err != nil {
		return "", err
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return "", fmt.Errorf("memory: load receipt signing key: %w", err)
	}
	if signPub == nil {
		return "", errors.New("memory: load receipt signing key: nil key")
	}
	rcp.IssuerPub = hex.EncodeToString(signPub.Compressed())
	signDigest, err := reasoning.ReceiptSignDigest(*rcp)
	if err != nil {
		return "", fmt.Errorf("memory: compute detached receipt sign digest: %w", err)
	}
	issuerSig, err := s.port.SignDigest(ctx, signDigest)
	if err != nil {
		return "", fmt.Errorf("memory: sign detached receipt: %w", err)
	}
	if len(issuerSig) == 0 {
		return "", errors.New("memory: sign detached receipt: empty signature")
	}
	rcp.IssuerSig = hex.EncodeToString(issuerSig)
	rcpHash, err := reasoning.ReceiptHash(*rcp)
	if err != nil {
		return "", err
	}
	return reasoning.ReceiptToken(rcpHash)
}

func (s *Service) buildSignedAdjudicationReceipt(ctx context.Context, spec adjReceiptSpec) (reasoning.Receipt, string, error) {
	var derivs []reasoning.DerivationStep
	var cites []reasoning.FragmentRef
	if spec.step != nil {
		cites = collectCitedFactRefsFromStep(spec.step)
		if !spec.redactDeriv {
			derivs = []reasoning.DerivationStep{*spec.step}
		}
	}
	checkRes := "verified"
	if spec.verdict == protocol.VerdictUnprovable {
		checkRes = "unverifiable"
	}
	rcpt := reasoning.Receipt{
		Answer:             fmt.Sprintf("%s: %s", spec.verdict, spec.queryAtom),
		FragmentRefs:       cites,
		CheckResult:        checkRes,
		ModelID:            reasoning.ModelIdentity{Provider: "nektar-robot-judge", Release: "mangle-go-deterministic"},
		Timestamp:          time.Now().Unix(),
		PolicyCommitHash:   spec.polRoot,
		OntologyCommitHash: spec.rulesRoot,
		Derivations:        derivs,
		Delegations:        spec.delegations,
		IssuerPub:          spec.issuerPubHex,
		TruthNote:          reasoning.TruthNote,
	}
	if s.port != nil {
		if n := protocol.NormalizeNetwork(s.port.Network()); n == "main" || n == "testnet" {
			rcpt.Network = n
		}
	}
	if spec.verdict == protocol.VerdictProven || (spec.verdict == protocol.VerdictDenied && spec.step != nil) {
		rcpt.GroundingTier = "formal"
	}
	if spec.zeroRetention {
		tok, err := s.signDetachedAdjudicationReceipt(ctx, &rcpt)
		return rcpt, tok, err
	}
	_, tok, _, err := s.signAndCommitReceipt(ctx, &rcpt, cites, false, nil)
	return rcpt, tok, err
}

// ListAdjudicationTransitions returns the shard's ordered v2 AdjudicationTransition audit ledger.
func (s *Service) ListAdjudicationTransitions(shard string) ([]protocol.AdjudicationTransition, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	s.adjChainMu.RLock()
	if cached, ok := s.adjChainCache[sh]; ok {
		cp := make([]protocol.AdjudicationTransition, len(cached))
		copy(cp, cached)
		s.adjChainMu.RUnlock()
		return cp, nil
	}
	s.adjChainMu.RUnlock()

	rows, err := s.db.ListAdjudicationTransitionRows(sh)
	if err == nil && len(rows) > 0 {
		out := make([]protocol.AdjudicationTransition, 0, len(rows))
		for _, r := range rows {
			var tr protocol.AdjudicationTransition
			if json.Unmarshal(r.BodyJSON, &tr) == nil {
				if r.AnchorBatchN >= 0 {
					tr.AnchorBatchN = r.AnchorBatchN
					tr.AnchorTxID = r.AnchorTxID
				}
				out = append(out, tr)
			}
		}
		s.cacheAdjudicationChain(sh, out)
		cp := make([]protocol.AdjudicationTransition, len(out))
		copy(cp, out)
		return cp, nil
	}
	return nil, nil
}

func (s *Service) cacheAdjudicationChain(shard string, chain []protocol.AdjudicationTransition) {
	s.adjChainMu.Lock()
	if s.adjChainCache == nil {
		s.adjChainCache = make(map[string][]protocol.AdjudicationTransition, 16)
	}
	if len(s.adjChainCache) >= 64 {
		clear(s.adjChainCache)
	}
	stored := make([]protocol.AdjudicationTransition, len(chain))
	copy(stored, chain)
	s.adjChainCache[shard] = stored
	s.adjChainMu.Unlock()
}
