package spendpolicy_test

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar-core/store"
)

const (
	brc181TestIssuerPubHex = "03e9a2463c5ecaaaac49dc3ac382cae02cec513d342ee9a6c18e842c344f7b2bfb"
	brc181VectorACanon     = `{"account_id":7,"can_create_children":false,"cb_burst_per_s":0,"cb_max_new_dests":0,"child_budget_ceiling":0,"delegation_depth":0,"dest_allowlist":["p2pkh:1111111111111111111111111111111111111111"],"dest_caps":[],"escalate_off_allowlist":false,"escalate_over_per_tx":false,"expiry_epoch":0,"issued_at":1752710400,"issuer":"03e9a2463c5ecaaaac49dc3ac382cae02cec513d342ee9a6c18e842c344f7b2bfb","max_fee":100,"nonce":"a1b2c3d4e5f60718","origin_token":"agt-marketplace-bidder-01","per_tx_cap":100,"period_cap":1000000000,"period_window_s":3600,"purpose":"per-query metering, payee at a stable address","rate_limit":1000000,"rate_window_s":60,"total_budget":1000,"type":"brc-181/agent-policy/1"}`
	brc181VectorADigest    = "60ce6f775987fcf1d7291a67f20c46fbb6ff09147cdbb30660617badf48e8882"
	brc181VectorASig       = "3044022025837bf6d69dec70d1bcfc715f939fbe4150c26b403455ac824f334cd28e956e02206cfd2b1f088eaf03321eb2a6f1964cbd2958e80dcc9700ae2ed89377009c0320"

	brc181VectorBCanon  = `{"account_id":7,"can_create_children":true,"cb_burst_per_s":3,"cb_max_new_dests":2,"child_budget_ceiling":250000,"delegation_depth":1,"dest_allowlist":["p2pkh:1111111111111111111111111111111111111111"],"dest_caps":[["script:76649d1560a19192282962c83a535b543b544dcf4da3d7ef89d428083435479f",5000]],"escalate_off_allowlist":false,"escalate_over_per_tx":false,"expiry_epoch":0,"issued_at":1752710400,"issuer":"03e9a2463c5ecaaaac49dc3ac382cae02cec513d342ee9a6c18e842c344f7b2bfb","max_fee":5000,"nonce":"0f0e0d0c0b0a0908","origin_token":"agt-marketplace-bidder-01","per_tx_cap":100000,"period_cap":1000000000,"period_window_s":3600,"purpose":"pay curated contacts, bounded","rate_limit":1000000,"rate_window_s":60,"total_budget":1000000000,"type":"brc-181/agent-policy/1"}`
	brc181VectorBDigest = "eab3434ad70de51918c2e23fa92972960508bdb1bdb064d77330bc23494cd93f"
	brc181VectorBSig    = "30440220362cbecaa6645a65f5ea433c82c9c188ab0ee2bd42501c6870ece9be775cb89c02203cb1d02b7878611d05330d4c39353326605b633e82cef0411dc4d8dd8a2dce5f"

	brc181VectorECanon  = `{"account_id":7,"can_create_children":false,"cb_burst_per_s":0,"cb_max_new_dests":0,"child_budget_ceiling":0,"delegation_depth":0,"dest_allowlist":["p2pkh:1111111111111111111111111111111111111111"],"dest_caps":[],"escalate_off_allowlist":false,"escalate_over_per_tx":false,"expiry_epoch":0,"issued_at":1752710400,"issuer":"03e9a2463c5ecaaaac49dc3ac382cae02cec513d342ee9a6c18e842c344f7b2bfb","max_fee":100,"nonce":"a1b2c3d4e5f60718","origin_token":"agt-marketplace-bidder-01","per_tx_cap":101,"period_cap":1000000000,"period_window_s":3600,"purpose":"per-query metering, payee at a stable address","rate_limit":1000000,"rate_window_s":60,"total_budget":1000,"type":"brc-181/agent-policy/1"}`
	brc181VectorEDigest = "133f839214bff451e3ea39eed0ae8c95c74dbe965fb3bf39f981e8358f498efe"
)

func i64(v int64) *int64 { return &v }

// testSignWithScalar424242 derives the throwaway BRC-181 test key (private scalar 424242) for test-only signing.
func testSignWithScalar424242(t *testing.T) (string, func([]byte) ([]byte, error)) {
	t.Helper()
	var privBytes [32]byte
	new(big.Int).SetInt64(424242).FillBytes(privBytes[:])
	priv, pub := ec.PrivateKeyFromBytes(privBytes[:])
	pubHex := hex.EncodeToString(pub.Compressed())
	if pubHex != brc181TestIssuerPubHex {
		t.Fatalf("scalar 424242 pubkey mismatch: got %s, want %s", pubHex, brc181TestIssuerPubHex)
	}
	halfN := new(big.Int).Rsh(ec.S256().N, 1)
	return pubHex, func(dig []byte) ([]byte, error) {
		sig, err := priv.Sign(dig)
		if err != nil {
			return nil, err
		}
		if sig.S.Cmp(halfN) > 0 {
			sig.S = new(big.Int).Sub(ec.S256().N, sig.S)
		}
		return sig.Serialize(), nil
	}
}

// TestBRC181OfficialVectorsABCE verifies Vectors A, B, C, and E from BRC-181 byte-for-byte.
func TestBRC181OfficialVectorsABCE(t *testing.T) {
	// Vector A: parse strict -> canonical bytes -> SHA256 -> verify official DER signature.
	pA, err := spendpolicy.ParsePolicyRecordStrict([]byte(brc181VectorACanon))
	if err != nil {
		t.Fatalf("Vector A parse: %v", err)
	}
	cA, err := pA.CanonicalPayloadBytes()
	if err != nil || string(cA) != brc181VectorACanon {
		t.Fatalf("Vector A canonical mismatch:\n got: %s\nwant: %s\nerr=%v", string(cA), brc181VectorACanon, err)
	}
	_, digA, err := pA.PayloadDigest()
	if err != nil || digA != brc181VectorADigest {
		t.Fatalf("Vector A digest mismatch: got %s, want %s", digA, brc181VectorADigest)
	}
	envA := &spendpolicy.SignedPolicyEnvelope{
		Payload:   pA,
		Sig:       spendpolicy.PolicySignature{Alg: spendpolicy.SignatureAlg, Issuer: brc181TestIssuerPubHex, Signature: brc181VectorASig},
		Canonical: brc181VectorACanon,
	}
	if verifiedDig, err := spendpolicy.VerifyPolicyEnvelope(envA, brc181TestIssuerPubHex); err != nil || verifiedDig != brc181VectorADigest {
		t.Fatalf("Vector A verify failed: dig=%s err=%v", verifiedDig, err)
	}

	// Vector B: per-destination script: cap + circuit breakers + delegation fields.
	pB, err := spendpolicy.ParsePolicyRecordStrict([]byte(brc181VectorBCanon))
	if err != nil {
		t.Fatalf("Vector B parse: %v", err)
	}
	cB, err := pB.CanonicalPayloadBytes()
	if err != nil || string(cB) != brc181VectorBCanon {
		t.Fatalf("Vector B canonical mismatch:\n got: %s\nwant: %s", string(cB), brc181VectorBCanon)
	}
	_, digB, _ := pB.PayloadDigest()
	if digB != brc181VectorBDigest {
		t.Fatalf("Vector B digest mismatch: got %s, want %s", digB, brc181VectorBDigest)
	}
	envB := &spendpolicy.SignedPolicyEnvelope{
		Payload:   pB,
		Sig:       spendpolicy.PolicySignature{Alg: spendpolicy.SignatureAlg, Issuer: brc181TestIssuerPubHex, Signature: brc181VectorBSig},
		Canonical: brc181VectorBCanon,
	}
	if _, err := spendpolicy.VerifyPolicyEnvelope(envB, brc181TestIssuerPubHex); err != nil {
		t.Fatalf("Vector B verify failed: %v", err)
	}

	// Vector C: canonical destinations (hex, raw bytes, []int, OP_RETURN).
	p2pkhHex := "76a914" + strings.Repeat("11", 20) + "88ac"
	p2pkhBytes, _ := hex.DecodeString(p2pkhHex)
	p2pkhInts := make([]int, len(p2pkhBytes))
	for i, b := range p2pkhBytes {
		p2pkhInts[i] = int(b)
	}
	for _, inp := range []any{p2pkhHex, p2pkhBytes, p2pkhInts} {
		dest, isData, err := spendpolicy.CanonicalDestination(inp)
		if err != nil || isData || dest != "p2pkh:"+strings.Repeat("11", 20) {
			t.Fatalf("Vector C P2PKH (%T): dest=%q isData=%v err=%v", inp, dest, isData, err)
		}
	}
	if dest, isData, err := spendpolicy.CanonicalDestination("52210300ff210300ee52ae"); err != nil || isData || dest != "script:76649d1560a19192282962c83a535b543b544dcf4da3d7ef89d428083435479f" {
		t.Fatalf("Vector C multisig script: dest=%q isData=%v err=%v", dest, isData, err)
	}
	if dest, isData, err := spendpolicy.CanonicalDestination("52210300aa88ac"); err != nil || isData || dest != "script:a0d411a4e1302e346978e9d905c9819548530cdba29850942e827aab8538303b" {
		t.Fatalf("Vector C wrong-len script: dest=%q isData=%v err=%v", dest, isData, err)
	}
	if dest, isData, err := spendpolicy.CanonicalDestination("6a04deadbeef"); err != nil || !isData || dest != "" {
		t.Fatalf("Vector C OP_RETURN: dest=%q isData=%v err=%v", dest, isData, err)
	}
	if dest, isData, err := spendpolicy.CanonicalDestination("006a04deadbeef"); err != nil || !isData || dest != "" {
		t.Fatalf("Vector C OP_FALSE OP_RETURN: dest=%q isData=%v err=%v", dest, isData, err)
	}

	// Vector E: 1-byte tamper (per_tx_cap 100 -> 101) MUST fail signature verification!
	pE, err := spendpolicy.ParsePolicyRecordStrict([]byte(brc181VectorECanon))
	if err != nil {
		t.Fatalf("Vector E parse: %v", err)
	}
	_, digE, _ := pE.PayloadDigest()
	if digE != brc181VectorEDigest {
		t.Fatalf("Vector E digest mismatch: got %s, want %s", digE, brc181VectorEDigest)
	}
	envE := &spendpolicy.SignedPolicyEnvelope{
		Payload: pE,
		Sig:     spendpolicy.PolicySignature{Alg: spendpolicy.SignatureAlg, Issuer: brc181TestIssuerPubHex, Signature: brc181VectorASig},
	}
	if _, err := spendpolicy.VerifyPolicyEnvelope(envE, brc181TestIssuerPubHex); !errors.Is(err, spendpolicy.ErrPolicyInvalidSig) {
		t.Fatalf("Vector E tamper MUST fail with ErrPolicyInvalidSig, got %v", err)
	}
	// Missing field, extra unknown field, and JSON boolean as integer MUST fail structural parse!
	missingField := strings.Replace(brc181VectorACanon, `"purpose":"per-query metering, payee at a stable address",`, "", 1)
	if _, err := spendpolicy.ParsePolicyRecordStrict([]byte(missingField)); !errors.Is(err, spendpolicy.ErrPolicyMalformed) {
		t.Fatalf("missing field must fail with ErrPolicyMalformed, got %v", err)
	}
	extraField := strings.TrimSuffix(brc181VectorACanon, "}") + `,"extra":1}`
	if _, err := spendpolicy.ParsePolicyRecordStrict([]byte(extraField)); !errors.Is(err, spendpolicy.ErrPolicyMalformed) {
		t.Fatalf("extra field must fail with ErrPolicyMalformed, got %v", err)
	}
	boolInt := strings.Replace(brc181VectorACanon, `"per_tx_cap":100`, `"per_tx_cap":true`, 1)
	if _, err := spendpolicy.ParsePolicyRecordStrict([]byte(boolInt)); !errors.Is(err, spendpolicy.ErrPolicyMalformed) {
		t.Fatalf("boolean integer must fail with ErrPolicyMalformed, got %v", err)
	}
}

// TestBRC181OfficialVectorDConcurrencyRollbackAndFeeRegimes verifies Vector D walk, 300-thread concurrency,
// fee <= max_fee vs fee > max_fee regimes, graduated dest_caps, and identity-based seq rollback.
func TestBRC181OfficialVectorDConcurrencyRollbackAndFeeRegimes(t *testing.T) {
	issuerPub, signFn := testSignWithScalar424242(t)
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	allowP2PKH := "76a914" + strings.Repeat("11", 20) + "88ac"
	otherP2PKH := "76a914" + strings.Repeat("22", 20) + "88ac"
	rawScript := "52210300ff210300ee52ae"

	makePolicy := func(nonce string, perTx, maxFee, total int64, destCaps []spendpolicy.DestCapEntry) *spendpolicy.SignedPolicyEnvelope {
		env, err := spendpolicy.SignPolicyPayload(spendpolicy.PolicyRecord{
			Type:          spendpolicy.PolicyType,
			OriginToken:   "agent1",
			AccountID:     1,
			Issuer:        issuerPub,
			IssuedAt:      1752710400,
			Nonce:         nonce,
			PerTxCap:      perTx,
			PeriodCap:     1_000_000_000,
			MaxFee:        maxFee,
			PeriodWindowS: 3600,
			TotalBudget:   total,
			DestAllowlist: []string{"p2pkh:" + strings.Repeat("11", 20)},
			RateLimit:     1_000_000,
			RateWindowS:   60,
			DestCaps:      destCaps,
		}, signFn)
		if err != nil {
			t.Fatal(err)
		}
		return env
	}

	// Sequential Vector D checks (rows 1-5) + OP_RETURN value rejection + noSend/sendWith/delayedBroadcast!
	al, err := spendpolicy.OpenAllowance(makePolicy("0101010101010101", 100, 100, 1000, nil), spendpolicy.AllowanceOptions{
		Store:              db,
		PinnedIssuerPubHex: issuerPub,
		AccountID:          1,
		AuditSink: func(spendpolicy.AuditEvent) {
			// Verify throwing audit sink is isolated and NEVER breaks spend decisions (§5.7)!
			panic("simulated audit sink failure")
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Row 1: pay 100 -> allowlisted P2PKH => ALLOW_AUTO, spent_total -> 100.
	v1 := al.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "agent1",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}},
	}, nil)
	if v1.Kind != spendpolicy.VerdictAllowAuto || al.Snapshot(0).SpentTotal != 100 {
		t.Fatalf("Vector D row 1 failed: %+v snap=%+v", v1, al.Snapshot(0))
	}
	_ = v1.Reservation.Commit("tx1")

	// Row 2: pay 101 -> REJECT "over per-tx cap"
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(101), LockingScript: allowP2PKH}}}, nil); v.Kind != spendpolicy.VerdictReject || !strings.HasPrefix(v.Reason, "over per-tx cap") {
		t.Fatalf("Vector D row 2: %+v", v)
	}
	// Row 3: off-allowlist P2PKH -> REJECT "off-allowlist destination(s)"
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(50), LockingScript: otherP2PKH}}}, nil); v.Kind != spendpolicy.VerdictReject || !strings.HasPrefix(v.Reason, "off-allowlist destination(s)") {
		t.Fatalf("Vector D row 3: %+v", v)
	}
	// Row 4: non-P2PKH raw script -> REJECT "off-allowlist destination(s)"
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(50), LockingScript: rawScript}}}, nil); v.Kind != spendpolicy.VerdictReject || !strings.HasPrefix(v.Reason, "off-allowlist destination(s)") {
		t.Fatalf("Vector D row 4: %+v", v)
	}
	// Row 5: origin "local-unspecified" -> REJECT "origin not bound to this agent policy"
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "local-unspecified", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1), LockingScript: allowP2PKH}}}, nil); v.Kind != spendpolicy.VerdictReject || !strings.HasPrefix(v.Reason, "origin not bound to this agent policy") {
		t.Fatalf("Vector D row 5: %+v", v)
	}
	// Non-zero OP_RETURN output -> REJECT "value on a data output"
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1), LockingScript: "6a04deadbeef"}}}, nil); v.Kind != spendpolicy.VerdictReject || v.Reason != "value on a data output" {
		t.Fatalf("non-zero OP_RETURN should reject: %+v", v)
	}
	// §7 noSend, sendWith, acceptDelayedBroadcast MUST reject!
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", NoSend: true, Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1), LockingScript: allowP2PKH}}}, nil); v.Kind != spendpolicy.VerdictReject || v.Reason != "noSend on the autonomous path" {
		t.Fatalf("noSend: %+v", v)
	}
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", SendWith: []string{"abcd"}, Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1), LockingScript: allowP2PKH}}}, nil); v.Kind != spendpolicy.VerdictReject || v.Reason != "sendWith on the autonomous path" {
		t.Fatalf("sendWith: %+v", v)
	}
	if v := al.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", AcceptDelayedBroadcast: true, Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1), LockingScript: allowP2PKH}}}, nil); v.Kind != spendpolicy.VerdictReject || v.Reason != "delayed broadcast on the autonomous path" {
		t.Fatalf("acceptDelayedBroadcast: %+v", v)
	}

	// Row 6: 300 concurrent goroutines each paying 100 sats from fresh 1000-sat budget -> EXACTLY 10 approvals, ZERO double-selected coins!
	dbConc, _ := store.Open(":memory:")
	t.Cleanup(func() { _ = dbConc.Close() })
	alConc, err := spendpolicy.OpenAllowance(makePolicy("0202020202020202", 100, 100, 1000, nil), spendpolicy.AllowanceOptions{
		Store:              dbConc,
		PinnedIssuerPubHex: issuerPub,
		AccountID:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg         sync.WaitGroup
		approvals  atomic.Int64
		coinCursor atomic.Int64
		coinMu     sync.Mutex
		usedCoins  = make(map[string]int)
	)
	for range 300 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := alConc.CheckAndReserve(spendpolicy.ActionRequest{
				Origin:  "agent1",
				Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}},
			}, func(reserved map[string]bool) (*spendpolicy.BuildTxResult, error) {
				// Pick the lowest non-reserved coin (simulating shared UTXO pool contention).
				for i := int64(0); i < 500; i++ {
					cid := fmt.Sprintf("utxo:%d", i)
					if !reserved[cid] {
						coinCursor.Add(1)
						return &spendpolicy.BuildTxResult{
							ReservedCoins: []string{cid},
							TracksFee:     true,
							FeeKnown:      true,
							FeeSats:       0,
						}, nil
					}
				}
				return nil, errors.New("no coins")
			})
			if v.Kind == spendpolicy.VerdictAllowAuto {
				approvals.Add(1)
				coinMu.Lock()
				for _, c := range v.Reservation.ReservedCoins {
					usedCoins[c]++
				}
				coinMu.Unlock()
				_ = v.Reservation.Commit("tx-conc")
			}
		}()
	}
	wg.Wait()
	if approvals.Load() != 10 || alConc.Snapshot(0).SpentTotal != 1000 {
		t.Fatalf("300-thread walk: approvals=%d spent=%d (want 10, 1000)", approvals.Load(), alConc.Snapshot(0).SpentTotal)
	}
	for cid, count := range usedCoins {
		if count != 1 {
			t.Fatalf("coin %s double-selected %d times!", cid, count)
		}
	}

	// Fee > max_fee regime (fee=150 > max_fee=100 => 0 approvals, spent_total=0) + UNKNOWN/negative fee checks (§5.3)!
	dbFee, _ := store.Open(":memory:")
	t.Cleanup(func() { _ = dbFee.Close() })
	alFee, err := spendpolicy.OpenAllowance(makePolicy("0303030303030303", 100, 100, 1000, nil), spendpolicy.AllowanceOptions{
		Store:              dbFee,
		PinnedIssuerPubHex: issuerPub,
		AccountID:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := alFee.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}}}, func(map[string]bool) (*spendpolicy.BuildTxResult, error) {
		return &spendpolicy.BuildTxResult{TracksFee: true, FeeKnown: false}, nil
	}); v.Kind != spendpolicy.VerdictReject || v.Reason != "fee could not be determined" {
		t.Fatalf("unknown fee: %+v", v)
	}
	if v := alFee.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}}}, func(map[string]bool) (*spendpolicy.BuildTxResult, error) {
		return &spendpolicy.BuildTxResult{TracksFee: true, FeeKnown: true, FeeSats: -5}, nil
	}); v.Kind != spendpolicy.VerdictReject || v.Reason != "negative fee rejected" {
		t.Fatalf("negative fee: %+v", v)
	}
	if v := alFee.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}}}, func(map[string]bool) (*spendpolicy.BuildTxResult, error) {
		return &spendpolicy.BuildTxResult{TracksFee: true, FeeKnown: true, FeeSats: 150}, nil
	}); v.Kind != spendpolicy.VerdictReject || v.Reason != "fee cap exceeded" {
		t.Fatalf("fee > max_fee: %+v", v)
	}
	if alFee.Snapshot(0).SpentTotal != 0 {
		t.Fatalf("fee rejections must not debit spent_total, got %d", alFee.Snapshot(0).SpentTotal)
	}

	// Graduated-trust dest_caps sub-case + Identity-based seq rollback sub-case (§6 / Vector D)!
	dbGrad, _ := store.Open(":memory:")
	t.Cleanup(func() { _ = dbGrad.Close() })
	scriptDest := "script:76649d1560a19192282962c83a535b543b544dcf4da3d7ef89d428083435479f"
	alGrad, err := spendpolicy.OpenAllowance(makePolicy("0404040404040404", 100000, 500, 1000000, []spendpolicy.DestCapEntry{
		{Dest: scriptDest, Cap: 5000},
	}), spendpolicy.AllowanceOptions{
		Store:              dbGrad,
		PinnedIssuerPubHex: issuerPub,
		AccountID:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	v5000 := alGrad.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(5000), LockingScript: rawScript}}}, nil)
	if v5000.Kind != spendpolicy.VerdictAllowAuto {
		t.Fatalf("dest_caps 5000 should allow: %+v", v5000)
	}
	_ = v5000.Reservation.Commit("tx5000")
	v5001 := alGrad.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(5001), LockingScript: rawScript}}}, nil)
	if v5001.Kind != spendpolicy.VerdictReject || v5001.Reason != "over per-destination cap" {
		t.Fatalf("dest_caps 5001 must reject: %+v", v5001)
	}

	// Identity-based rollback (A=100 seq 1, B=30 seq 2 -> rollback A leaves period_spent=5030 & B commits cleanly!).
	vA := alGrad.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}}}, nil)
	vB := alGrad.CheckAndReserve(spendpolicy.ActionRequest{Origin: "agent1", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(30), LockingScript: allowP2PKH}}}, nil)
	if err := vA.Reservation.Rollback("pre-broadcast fail"); err != nil {
		t.Fatal(err)
	}
	if err := vB.Reservation.Commit("txB"); err != nil {
		t.Fatal(err)
	}
	snapGrad := alGrad.Snapshot(0)
	if snapGrad.SpentTotal != 5030 || snapGrad.PeriodSpent != 5030 {
		t.Fatalf("identity-based rollback failed: spent=%d period=%d (want 5030)", snapGrad.SpentTotal, snapGrad.PeriodSpent)
	}
}

// TestBRC181RestartDurabilitySupersessionDelegationAndTokens verifies disk SQLite restart durability
// of counters, latched burst freeze, (issued_at, nonce) supersession, single-ledger-per-envelope claim,
// broadcast-uncertainty reconciliation, child delegation bounds, and constant-time TokenRegistry.
func TestBRC181RestartDurabilitySupersessionDelegationAndTokens(t *testing.T) {
	issuerPub, signFn := testSignWithScalar424242(t)
	dbPath := filepath.Join(t.TempDir(), "brc181.sqlite")
	allowP2PKH := "76a914" + strings.Repeat("11", 20) + "88ac"

	db1, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	env1, err := spendpolicy.SignPolicyPayload(spendpolicy.PolicyRecord{
		Type:               spendpolicy.PolicyType,
		OriginToken:        "bot-restart",
		AccountID:          9,
		Issuer:             issuerPub,
		IssuedAt:           1752710400,
		Nonce:              "0000000000000001",
		PerTxCap:           500,
		PeriodCap:          2000,
		MaxFee:             100,
		PeriodWindowS:      3600,
		TotalBudget:        5000,
		DestAllowlist:      []string{"p2pkh:" + strings.Repeat("11", 20)},
		RateLimit:          100,
		RateWindowS:        60,
		CBBurstPerS:        2,
		CanCreateChildren:  true,
		DelegationDepth:    0,
		ChildBudgetCeiling: 1000,
	}, signFn)
	if err != nil {
		t.Fatal(err)
	}
	al1, err := spendpolicy.OpenAllowance(env1, spendpolicy.AllowanceOptions{
		Store:              db1,
		PinnedIssuerPubHex: issuerPub,
		AccountID:          9,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Two spends pass burst limit (2/s); third trips circuit breaker and LATCHES durable freeze!
	for range 2 {
		v := al1.CheckAndReserve(spendpolicy.ActionRequest{Origin: "bot-restart", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(200), LockingScript: allowP2PKH}}}, nil)
		if v.Kind != spendpolicy.VerdictAllowAuto {
			t.Fatalf("spend failed: %+v", v)
		}
		_ = v.Reservation.Commit("tx-ok")
	}
	vTrip := al1.CheckAndReserve(spendpolicy.ActionRequest{Origin: "bot-restart", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(200), LockingScript: allowP2PKH}}}, nil)
	if vTrip.Kind != spendpolicy.VerdictReject || vTrip.Reason != "circuit breaker: burst" {
		t.Fatalf("expected burst breaker trip, got %+v", vTrip)
	}
	// Close DB to simulate full process restart!
	if err := db1.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen DB on disk: frozen state, spent_total=400, period_spent=400 MUST survive restart (§6/§9)!
	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()

	al2, err := spendpolicy.LoadExistingAllowance(9, "bot-restart", spendpolicy.AllowanceOptions{
		Store:              db2,
		PinnedIssuerPubHex: issuerPub,
		AccountID:          9,
	})
	if err != nil {
		t.Fatalf("LoadExistingAllowance after restart: %v", err)
	}
	snap := al2.Snapshot(0)
	if !snap.Frozen || snap.SpentTotal != 400 || snap.PeriodSpent != 400 {
		t.Fatalf("restart lost durable state: %+v", snap)
	}
	// Attempting to open a DIFFERENT account ledger with the same envelope fails ErrAccountMismatch;
	// attempting to supersede with equal or older (issued_at, nonce) fails ErrPolicySuperseded!
	if _, err := spendpolicy.OpenAllowance(env1, spendpolicy.AllowanceOptions{Store: db2, PinnedIssuerPubHex: issuerPub, AccountID: 10}); !errors.Is(err, spendpolicy.ErrAccountMismatch) {
		t.Fatalf("expected ErrAccountMismatch, got %v", err)
	}
	if err := al2.SupersedePolicy(env1); !errors.Is(err, spendpolicy.ErrPolicySuperseded) {
		t.Fatalf("equal (issued_at, nonce) must fail ErrPolicySuperseded, got %v", err)
	}
	// Same second with strictly greater nonce succeeds (§9 total order)!
	env2Payload := env1.Payload
	env2Payload.Nonce = "0000000000000002"
	env2Payload.CBBurstPerS = 10
	env2, _ := spendpolicy.SignPolicyPayload(env2Payload, signFn)
	if err := al2.SupersedePolicy(env2); err != nil {
		t.Fatalf("strictly greater nonce supersession failed: %v", err)
	}
	// Replaying env1 after env2 MUST fail ErrPolicySuperseded!
	if err := al2.SupersedePolicy(env1); !errors.Is(err, spendpolicy.ErrPolicySuperseded) {
		t.Fatalf("replaying older policy after supersession must fail, got %v", err)
	}

	// Attended unfreeze + broadcast uncertainty fail-closed + reconciliation!
	if err := al2.Unfreeze(); err != nil {
		t.Fatal(err)
	}
	vUnc := al2.CheckAndReserve(spendpolicy.ActionRequest{Origin: "bot-restart", Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(100), LockingScript: allowP2PKH}}}, func(map[string]bool) (*spendpolicy.BuildTxResult, error) {
		return &spendpolicy.BuildTxResult{ReservedCoins: []string{"coin:99"}}, nil
	})
	if vUnc.Kind != spendpolicy.VerdictAllowAuto {
		t.Fatal(vUnc)
	}
	if err := vUnc.Reservation.MarkBroadcastUncertain(errors.New("timeout")); !errors.Is(err, spendpolicy.ErrBroadcastUncertain) {
		t.Fatalf("expected ErrBroadcastUncertain, got %v", err)
	}
	if !al2.ReservedCoinsSnapshot()["coin:99"] || al2.Snapshot(0).SpentTotal != 500 {
		t.Fatalf("uncertain broadcast must keep coin reserved and debit held")
	}
	if err := al2.ReconcileReservation(vUnc.Reservation.Seq, false); err != nil {
		t.Fatal(err)
	}
	if al2.ReservedCoinsSnapshot()["coin:99"] || al2.Snapshot(0).SpentTotal != 400 {
		t.Fatalf("reconcile(confirmed=false) should release coin and refund debit, got spent=%d", al2.Snapshot(0).SpentTotal)
	}

	// Child delegation attenuation (§3.5): exceeding child_budget_ceiling MUST fail ErrDelegationDenied!
	childBad := env1.Payload
	childBad.DelegationDepth = 1
	childBad.CanCreateChildren = false
	childBad.ChildBudgetCeiling = 0
	childBad.TotalBudget = 1500 // > parent child_budget_ceiling (1000)
	if err := spendpolicy.ValidateChildPolicy(env1.Payload, childBad, 2); !errors.Is(err, spendpolicy.ErrDelegationDenied) {
		t.Fatalf("child over ceiling must fail ErrDelegationDenied, got %v", err)
	}
	childGood := childBad
	childGood.TotalBudget = 1000
	if err := spendpolicy.ValidateChildPolicy(env1.Payload, childGood, 2); err != nil {
		t.Fatalf("valid attenuated child failed: %v", err)
	}

	// Constant-time opt-in TokenRegistry (§4/§9/§10).
	reg := spendpolicy.NewTokenRegistry()
	tok, err := reg.Mint("bot-restart", al2)
	if err != nil || !strings.HasPrefix(tok, spendpolicy.AgentTokenPrefix) {
		t.Fatalf("TokenRegistry.Mint: tok=%q err=%v", tok, err)
	}
	if b, ok := reg.Resolve(tok); !ok || b.AgentID != "bot-restart" || b.AccountID != 9 {
		t.Fatalf("TokenRegistry.Resolve failed: %+v ok=%v", b, ok)
	}
	reg.Revoke(tok)
	if _, ok := reg.Resolve(tok); ok {
		t.Fatal("revoked token still resolved!")
	}
	_ = time.Second
}

func TestBRC181_EscalationCombinedChecksCheck1ReEntryAndUncertainTxID(t *testing.T) {
	issuerPub, signFn := testSignWithScalar424242(t)
	dbPath := filepath.Join(t.TempDir(), "esc.sqlite")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	allowP2PKH := "76a914" + strings.Repeat("11", 20) + "88ac"
	offP2PKH := "76a914" + strings.Repeat("22", 20) + "88ac"

	// 1. Policy with escalate_over_per_tx=true AND escalate_off_allowlist=false:
	// hitting BOTH Check 4 and Check 5 must REJECT immediately at Check 5 (never waste operator review!).
	polOnlyPerTx := spendpolicy.PolicyRecord{
		Type:                 spendpolicy.PolicyType,
		OriginToken:          "bot-esc-1",
		AccountID:            21,
		Issuer:               issuerPub,
		IssuedAt:             1700000100,
		Nonce:                "00000000000000aa",
		PerTxCap:             1000,
		PeriodCap:            2500,
		MaxFee:               300,
		PeriodWindowS:        3600,
		TotalBudget:          3000,
		DestAllowlist:        []string{"p2pkh:" + strings.Repeat("11", 20)},
		RateLimit:            10,
		RateWindowS:          60,
		Purpose:              "esc-test-1",
		EscalateOverPerTx:    true,
		EscalateOffAllowlist: false,
	}
	env1, err := spendpolicy.SignPolicyPayload(polOnlyPerTx, signFn)
	if err != nil {
		t.Fatal(err)
	}
	al1, err := spendpolicy.OpenAllowance(env1, spendpolicy.AllowanceOptions{
		Store:               db,
		PinnedIssuerPubHex:  issuerPub,
		AccountID:           21,
		HasAttendedEscalate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vDoomed := al1.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "bot-esc-1",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1500), LockingScript: offP2PKH}},
	}, nil)
	if vDoomed.Kind != spendpolicy.VerdictReject || !strings.HasPrefix(vDoomed.Reason, "off-allowlist") {
		t.Fatalf("expected immediate Check 5 REJECT when escalate_off_allowlist=false, got %+v", vDoomed)
	}

	// 2. Policy with BOTH escalate_over_per_tx=true AND escalate_off_allowlist=true:
	// hitting both yields ONE combined VerdictEscalate (zero reservation / zero debit).
	polBoth := polOnlyPerTx
	polBoth.OriginToken = "bot-esc-2"
	polBoth.AccountID = 22
	polBoth.Nonce = "00000000000000bb"
	polBoth.EscalateOffAllowlist = true
	env2, err := spendpolicy.SignPolicyPayload(polBoth, signFn)
	if err != nil {
		t.Fatal(err)
	}
	al2, err := spendpolicy.OpenAllowance(env2, spendpolicy.AllowanceOptions{
		Store:               db,
		PinnedIssuerPubHex:  issuerPub,
		AccountID:           22,
		HasAttendedEscalate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vBoth := al2.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "bot-esc-2",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1500), LockingScript: offP2PKH}},
	}, nil)
	if vBoth.Kind != spendpolicy.VerdictEscalate || vBoth.EscalationKind != spendpolicy.EscalateBoth {
		t.Fatalf("expected combined EscalateBoth verdict, got %+v", vBoth)
	}
	if vBoth.Reservation != nil || al2.Snapshot(0).SpentTotal != 0 {
		t.Fatalf("ESCALATE must not reserve or debit funds")
	}

	// 3. Re-entry with ONLY AllowOverPerTx still hits Check 5 (approving one bound cannot bypass another!).
	vPartialWaiver := al2.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "bot-esc-2",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1500), LockingScript: offP2PKH}},
		Waivers: &spendpolicy.EscalationWaivers{ApprovalID: "esc-1", AllowOverPerTx: true},
	}, nil)
	if vPartialWaiver.Kind != spendpolicy.VerdictEscalate || vPartialWaiver.EscalationKind != spendpolicy.EscalateOffAllowlist {
		t.Fatalf("single waiver must not bypass Check 5, got %+v", vPartialWaiver)
	}

	// 4. Re-entry while FROZEN fails Check 1 even with both waivers!
	if err := al2.Freeze("operator kill"); err != nil {
		t.Fatal(err)
	}
	vFrozen := al2.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "bot-esc-2",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1500), LockingScript: offP2PKH}},
		Waivers: &spendpolicy.EscalationWaivers{ApprovalID: "esc-1", AllowOverPerTx: true, AllowOffAllowlist: true},
	}, nil)
	if vFrozen.Kind != spendpolicy.VerdictReject || !strings.HasPrefix(vFrozen.Reason, "frozen:") {
		t.Fatalf("Check 1 freeze must override waivers, got %+v", vFrozen)
	}
	if err := al2.Unfreeze(); err != nil {
		t.Fatal(err)
	}

	// 5. Re-entry exceeding period_cap (2600 > 2500) STILL fails Check 7!
	vPeriod := al2.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "bot-esc-2",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(2600), LockingScript: allowP2PKH}},
		Waivers: &spendpolicy.EscalationWaivers{ApprovalID: "esc-2", AllowOverPerTx: true},
	}, nil)
	if vPeriod.Kind != spendpolicy.VerdictReject || vPeriod.Reason != "over period cap" {
		t.Fatalf("Check 7 period cap must still reject on Check-1 re-entry, got %+v", vPeriod)
	}

	// 6. Valid Check-1 re-entry with both waivers passes, checks §5.3 fee, debits atomically, and persists uncertain txid!
	vOK := al2.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:  "bot-esc-2",
		Outputs: []spendpolicy.ActionOutput{{Satoshis: i64(1500), LockingScript: offP2PKH}},
		Waivers: &spendpolicy.EscalationWaivers{ApprovalID: "esc-3", AllowOverPerTx: true, AllowOffAllowlist: true},
	}, func(map[string]bool) (*spendpolicy.BuildTxResult, error) {
		return &spendpolicy.BuildTxResult{
			ReservedCoins: []string{"vault:0"},
			TracksFee:     true,
			FeeKnown:      true,
			FeeSats:       250,
		}, nil
	})
	if vOK.Kind != spendpolicy.VerdictAllowAuto || vOK.Reservation == nil {
		t.Fatalf("expected Check-1 re-entry ALLOW_AUTO, got %+v", vOK)
	}
	if al2.Snapshot(0).SpentTotal != 1750 {
		t.Fatalf("expected atomic debit 1750, got %d", al2.Snapshot(0).SpentTotal)
	}
	wantTxID := strings.Repeat("ab", 32)
	if err := vOK.Reservation.MarkBroadcastUncertainTx(spendpolicy.UncertainTxMeta{
		TxID:        wantTxID,
		DestAddress: "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa",
		ChangeVout:  1,
		ChangeSats:  3250,
	}, errors.New("arc timeout")); !errors.Is(err, spendpolicy.ErrBroadcastUncertain) {
		t.Fatalf("expected ErrBroadcastUncertain, got %v", err)
	}
	snap := al2.Snapshot(0)
	if len(snap.UncertainReservations) != 1 || snap.UncertainReservations[0].TxID != wantTxID || snap.UncertainReservations[0].ChangeSats != 3250 {
		t.Fatalf("expected persisted uncertain reservation with txid=%s, got %+v", wantTxID, snap.UncertainReservations)
	}
}
