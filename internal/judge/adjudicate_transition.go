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

func computeAdjudicationOutputDigest(
	verdict protocol.AdjudicationVerdict,
	queryAtom, derivDigest string,
	compiled *render.CompiledOutput,
) string {
	compiledDigest := ""
	if compiled != nil {
		compiledDigest = compiled.OutputDigest
	}
	return core.ToHex(core.DSHA256(core.Concat(
		[]byte("nektar:adj-out:v2"),
		core.Field([]byte(verdict)),
		core.Field([]byte(queryAtom)),
		core.Field([]byte(derivDigest)),
		core.Field([]byte(compiledDigest)),
	)))
}

func (s *Service) appendAdjudicationTransition(
	ctx context.Context,
	shard string,
	tr protocol.AdjudicationTransition,
	issuerPubHex string,
) (protocol.AdjudicationTransition, error) {
	unlock := s.lockShard(shard)
	defer unlock()

	s.issuerLogMu.Lock()
	defer s.issuerLogMu.Unlock()
	s.ensureIssuerHeadLoadedLocked()

	var finalized protocol.AdjudicationTransition
	var pendingHead IssuerTransparencyHead
	_, err := s.db.AppendAdjudicationTransitionWithKV(shard, func(nextSeq uint64, prevPostStateRoot string) (store.AdjudicationTransitionRow, error) {
		cand := tr
		cand.Seq = nextSeq
		if nextSeq == 1 || strings.TrimSpace(prevPostStateRoot) == "" {
			cand.PreStateRoot = strings.Repeat("0", 64)
		} else {
			cand.PreStateRoot = prevPostStateRoot
		}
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
		return protocol.AdjudicationTransition{}, fmt.Errorf("memory: persist adjudication transition: %w", err)
	}
	s.issuerHead = pendingHead
	s.adjChainMu.Lock()
	if existing, ok := s.adjChainCache[shard]; ok && uint64(len(existing))+1 == finalized.Seq {
		s.adjChainCache[shard] = append(existing, finalized)
	} else {
		delete(s.adjChainCache, shard)
	}
	s.adjChainMu.Unlock()
	return finalized, nil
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
	if err != nil || signPub == nil {
		if err == nil {
			err = errors.New("nil signing public key")
		}
		return "", fmt.Errorf("memory: load receipt signing key: %w", err)
	}
	rcp.IssuerPub = hex.EncodeToString(signPub.Compressed())
	signDigest, err := reasoning.ReceiptSignDigest(*rcp)
	if err != nil {
		return "", fmt.Errorf("memory: compute detached receipt sign digest: %w", err)
	}
	issuerSig, err := s.port.SignDigest(ctx, signDigest)
	if err != nil || len(issuerSig) == 0 {
		if err == nil {
			err = errors.New("empty signature")
		}
		return "", fmt.Errorf("memory: sign detached receipt: %w", err)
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
		if err != nil {
			return reasoning.Receipt{}, "", err
		}
		return rcpt, tok, nil
	}
	_, tok, _, err := s.signAndCommitReceipt(ctx, &rcpt, cites, false, nil)
	if err != nil {
		return reasoning.Receipt{}, "", err
	}
	return rcpt, tok, nil
}
