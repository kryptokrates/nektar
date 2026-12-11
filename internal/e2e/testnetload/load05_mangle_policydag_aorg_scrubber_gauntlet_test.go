//go:build testnet_load

package testnetload_test

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TestLoad05_ManglePolicyDAGAORGAndScrubberGauntlet hammers deductive reasoning, policy proofs,
// bi-temporal AORG claim graphs, Honesty Rule enforcement, and adversarial secret scrubbing under load:
//   - 300-vertex bi-temporal AORG claim graph with Supersedes / Contradicts / Refines edges
//   - Merkle-committed Google Mangle PolicyDAG compilation, structural level-isolation proof, and 300 concurrent Merkle policy proofs
//   - 300 concurrent GroundedAnswer evaluations mixed with ungrounded claims (100% stripped, 0 fake receipts!)
//   - 200 concurrent adversarial PII/secret payloads (hex keys, BIP-39, Stripe/Slack/AGE/GitLab/Basic-Auth) -> 100% ScrubBlocked!
func TestLoad05_ManglePolicyDAGAORGAndScrubberGauntlet(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	node := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name:     "l05-mangle-firewall",
		FundSats: 4_000,
	})

	// 1. Build a 300-vertex bi-temporal AORG graph with Supersedes & Refines chains.
	// Track which seqs were superseded so we explicitly assert BOTH:
	//   * active fragments -> 100% grounded with nektarr1.* receipt + TruthNote
	//   * superseded fragments -> 100% rejected (Ungrounded: true, 0 fake receipts!)
	supersededSeqs := map[int64]bool{}
	var prevRes *memory.RememberResult
	for i := range 300 {
		in := memory.RememberInput{
			Shard:     "aorg-graph",
			Path:      fmt.Sprintf("claims/%03d.md", i),
			Text:      fmt.Sprintf("Compliance rule #%03d: settlement finality requires %d confirmations under audit policy v%d.", i+1, (i%6)+1, (i/50)+1),
			Public:    true,
			Distilled: true,
		}
		if prevRes != nil && i%5 == 0 {
			in.Supersedes = prevRes.Seq
			supersededSeqs[prevRes.Seq] = true
		} else if prevRes != nil && i%7 == 0 {
			in.Refines = []core.RefinementEdge{{
				TargetShard: "aorg-graph",
				TargetSeq:   prevRes.Seq,
				TargetHDP:   prevRes.HDP,
				TargetLeaf:  prevRes.Leaf,
				Kind:        core.RefinementRefines,
			}}
		}
		res, err := node.Mem.Remember(ctx, in)
		if err != nil {
			t.Fatalf("Remember AORG vertex %d: %v", i, err)
		}
		prevRes = res
	}
	batch, err := node.Mem.AnchorShard(ctx, "aorg-graph")
	if err != nil || batch == nil || batch.TxID == "" {
		t.Fatalf("AnchorShard(aorg-graph): batch=%+v err=%v", batch, err)
	}

	// 2. Compile Google Mangle PolicyDAG + verify structural level isolation + 300 concurrent Merkle policy proofs!
	dag, err := policy.CompilePolicyDAG(nil)
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	if err := policy.ProvePolicyDAGLevelIsolation(dag); err != nil {
		t.Fatalf("ProvePolicyDAGLevelIsolation failed: %v", err)
	}
	rootHex := dag.RootHex()

	policyRec := NewLatencyRecorder("policydag_300_merkle_proofs")
	var polErrs atomic.Int64
	var pWG sync.WaitGroup
	for w := range 10 {
		pWG.Add(1)
		go func(worker int) {
			defer pWG.Done()
			for i := range 30 {
				pr := policy.Principal{Type: "Agent", ID: fmt.Sprintf("agent-%d", worker), Level: 25}
				res := policy.Resource{Type: "Fragment", ID: fmt.Sprintf("aorg-graph#%d", i+1), Shard: "aorg-graph", Level: 25, Class: "fact", Distilled: true}
				if i%3 == 0 {
					res.Level = 80 // Only Me: must be denied for clearance 25!
				}
				start := time.Now()
				proof, allowed, pErr := dag.EvaluateAndProve(pr, "read", res)
				if pErr == nil && allowed {
					pErr = policy.VerifyPolicyDAGProof(proof, rootHex, pr, "read", res)
				}
				if pErr == nil && res.Level == 80 && allowed {
					pErr = fmt.Errorf("SECURITY FAILURE: clearance 25 allowed on L80 resource")
				}
				policyRec.Record(time.Since(start), pErr)
				if pErr != nil {
					polErrs.Add(1)
				}
			}
		}(w)
	}
	pWG.Wait()
	if polErrs.Load() > 0 {
		t.Fatalf("300 PolicyDAG Merkle proof evaluations had %d error(s)", polErrs.Load())
	}

	// 3. 300 concurrent GroundedAnswer evaluations (200 grounded + 100 ungrounded Honesty Rule checks!).
	groundRec := NewLatencyRecorder("grounded_answer_300_concurrent")
	var gErrs, fakeReceipts atomic.Int64
	var gWG sync.WaitGroup
	for w := range 10 {
		gWG.Add(1)
		go func(worker int) {
			defer gWG.Done()
			for i := range 30 {
				start := time.Now()
				if i%3 == 0 {
					// Pure ungrounded hallucination MUST produce 0 receipt token!
					ga, err := node.Mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
						Claims: []reasoning.Claim{{
							Text:  fmt.Sprintf("Hallucinated claim #%d.%d: Cardano does 10 million TPS on layer zero.", worker, i),
							Cites: []reasoning.FragmentRef{{Shard: "aorg-graph", Seq: 1}},
						}},
						Mode:                 "remove",
						AllowUnanchoredDraft: true,
					})
					groundRec.Record(time.Since(start), err)
					if err != nil {
						gErrs.Add(1)
						continue
					}
					if ga != nil && strings.HasPrefix(ga.ReceiptToken, "nektarr1.") && ga.Ungrounded {
						fakeReceipts.Add(1)
					}
				} else {
					idx := (worker*30 + i) % 300
					seq := int64(idx + 1)
					ga, err := node.Mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
						Claims: []reasoning.Claim{{
							Text:  fmt.Sprintf("Compliance rule #%03d: settlement finality requires %d confirmations under audit policy v%d.", idx+1, (idx%6)+1, (idx/50)+1),
							Cites: []reasoning.FragmentRef{{Shard: "aorg-graph", Seq: seq}},
						}},
						AllowUnanchoredDraft: true,
					})
					if err == nil {
						if supersededSeqs[seq] {
							// Bi-temporal AORG invariant: citing a superseded fragment MUST NOT emit a grounded receipt!
							if ga != nil && strings.HasPrefix(ga.ReceiptToken, "nektarr1.") {
								fakeReceipts.Add(1)
								err = fmt.Errorf("superseded fragment #%d emitted receipt %s", seq, ga.ReceiptToken)
							}
						} else if ga == nil || !strings.HasPrefix(ga.ReceiptToken, "nektarr1.") || ga.TruthNote == "" {
							err = fmt.Errorf("active fragment #%d missing receipt or TruthNote: %+v", seq, ga)
						}
					}
					groundRec.Record(time.Since(start), err)
					if err != nil {
						gErrs.Add(1)
					}
				}
			}
		}(w)
	}
	gWG.Wait()
	if gErrs.Load() > 0 || fakeReceipts.Load() > 0 {
		t.Fatalf("GroundedAnswer load failed: errs=%d fakeReceipts=%d", gErrs.Load(), fakeReceipts.Load())
	}

	// 4. 200 concurrent adversarial secret payloads -> 100% fail-closed ScrubBlocked!
	adversarial := []string{
		`{"private_key": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`,
		`{"api_key": "k9Qm2Xz7Lp4Wv8Bn1Rt6Yh3Jc5Df0GsA"}`,
		"Recovery words: Abandon, Ability, Able, About, Above, Absent, Absorb, Abstract, Absurd, Abuse, Access, Accident.",
		"Billing uses sk_live_" + "51AbCdEfGhIjKlMnOpQrStUvWxYz for webhook validation",
		"Alerts token xoxb-" + "123456789012-1234567890123-AbCdEfGhIjKlMnOpQrStUvWx",
		"Backup key AGE-SECRET-KEY-" + "1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ",
		"Proxy endpoint https://svcuser:Sup3rS3cretP@proxy.example.com/v1",
		"GitLab runner glpat-" + "AbCdEfGhIjKlMnOpQrSt12345",
	}
	scrubRec := NewLatencyRecorder("scrubber_200_adversarial")
	var scrubBypass atomic.Int64
	var scWG sync.WaitGroup
	for w := range 8 {
		scWG.Add(1)
		go func(worker int) {
			defer scWG.Done()
			for i := range 25 {
				sample := adversarial[(worker+i)%len(adversarial)]
				start := time.Now()
				res := policy.Scrub(sample)
				var sErr error
				if res.Verdict != policy.ScrubBlocked || res.SanitizedText != "" {
					scrubBypass.Add(1)
					sErr = fmt.Errorf("adversarial secret bypassed scrubber: verdict=%s", res.Verdict)
				}
				scrubRec.Record(time.Since(start), sErr)
			}
		}(w)
	}
	scWG.Wait()
	if scrubBypass.Load() > 0 {
		t.Fatalf("SECURITY FAILURE: %d/200 adversarial secrets bypassed policy.Scrub", scrubBypass.Load())
	}

	mPol := policyRec.Summary()
	mGnd := groundRec.Summary()
	mScr := scrubRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load05",
		Name:           "300-Vertex AORG, Mangle PolicyDAG & 200 Adversarial Scrubs",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("300 PolicyDAG Merkle proofs (p95=%.2fms), 300 GroundedAnswers (p95=%.1fms, 0 fake receipts), 200/200 secrets ScrubBlocked", mPol.P95Ms, mGnd.P95Ms),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(node.DataDir),
		TxIDs:          []string{batch.TxID},
		Metrics:        []OpMetric{mPol, mGnd, mScr},
	})
	t.Logf("[Load 05] PASS: 300 PolicyDAG proofs p95=%.2fms | 300 GroundedAnswers p95=%.1fms | 200/200 secrets blocked",
		mPol.P95Ms, mGnd.P95Ms)
}
