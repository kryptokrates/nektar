package market

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestReconcileBooksVerifiesArchivedV1AndRejectsTamperedV1(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer db.Close()

	sellerPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("NewPrivateKey seller: %v", err)
	}
	buyerPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("NewPrivateKey buyer: %v", err)
	}

	dr := DealReceipt{
		Version:       1,
		DealID:        "want-legacy-v1-001",
		OfferID:       "off-legacy-v1-001",
		BuyerPub:      buyerPriv.PubKey().ToDERHex(),
		SellerPub:     sellerPriv.PubKey().ToDERHex(),
		PriceSats:     50,
		PaymentTxID:   strings.Repeat("ab", 32),
		KeyCommitment: strings.Repeat("cd", 32),
		FragmentLeaf:  strings.Repeat("ef", 32),
		SettledAt:     1795955285,
	}
	mpe, err := core.BuildMPE(legacyV1CanonicalFields(dr))
	if err != nil {
		t.Fatalf("BuildMPE v1: %v", err)
	}
	dr.FieldsRoot = mpe.RootHex
	frBytes, _ := hex.DecodeString(dr.FieldsRoot)
	digest := legacyV1DealReceiptDigest(dr, frBytes)

	sSig, err := sellerPriv.Sign(digest)
	if err != nil {
		t.Fatalf("seller sign: %v", err)
	}
	bSig, err := buyerPriv.Sign(digest)
	if err != nil {
		t.Fatalf("buyer sign: %v", err)
	}
	dr.SellerSig = hex.EncodeToString(sSig.Serialize())
	dr.BuyerSig = hex.EncodeToString(bSig.Serialize())

	// Live verification MUST remain strictly v2-only (fail closed with clear version error).
	if liveVR := VerifyDealReceipt(dr, false); liveVR.OK || !strings.Contains(liveVR.Error, "version v1") {
		t.Fatalf("expected live VerifyDealReceipt to reject legacy v1 with version error, got %+v", liveVR)
	}

	rawJSON, _ := json.Marshal(dr)
	if err := db.SaveDeal(store.DealRecord{
		DealID:          dr.DealID,
		Role:            "seller",
		Status:          "settled",
		PriceSats:       50,
		PaymentTxID:     dr.PaymentTxID,
		DealReceiptJSON: rawJSON,
	}); err != nil {
		t.Fatalf("SaveDeal valid v1: %v", err)
	}

	rep, err := ReconcileBooks(db, nil, time.Now())
	if err != nil {
		t.Fatalf("ReconcileBooks valid v1: %v", err)
	}
	if !rep.OK || rep.InvalidReceipts != 0 || rep.LegacyV1Receipts != 1 || rep.BilateralReceipts != 1 {
		t.Fatalf("expected archived valid v1 to reconcile cleanly, got %+v", rep)
	}

	// Tampered archived v1 receipt MUST still fail closed as InvalidReceipts=1!
	tampered := dr
	tampered.PriceSats = 999
	tamperedJSON, _ := json.Marshal(tampered)
	if err := db.SaveDeal(store.DealRecord{
		DealID:          "want-legacy-v1-tampered",
		Role:            "seller",
		Status:          "settled",
		PriceSats:       999,
		PaymentTxID:     dr.PaymentTxID,
		DealReceiptJSON: tamperedJSON,
	}); err != nil {
		t.Fatalf("SaveDeal tampered v1: %v", err)
	}

	rep2, err := ReconcileBooks(db, nil, time.Now())
	if err != nil {
		t.Fatalf("ReconcileBooks tampered v1: %v", err)
	}
	if rep2.OK || rep2.InvalidReceipts != 1 {
		t.Fatalf("expected tampered v1 receipt to fail reconciliation, got %+v", rep2)
	}
}
