package market

import (
	"errors"
	"testing"

	"github.com/kryptokrates/nektar/internal/store"
)

func TestDealRevisionFencingAndTerminalMonotonicity(t *testing.T) {
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Initial insert gets revision=1.
	if err := db.SaveDeal(store.DealRecord{DealID: "d-fence", Role: "buyer", Status: "open"}); err != nil {
		t.Fatalf("initial SaveDeal: %v", err)
	}
	r1, err := db.GetDeal("d-fence")
	if err != nil || r1.Revision != 1 {
		t.Fatalf("expected revision 1, got %+v err=%v", r1, err)
	}

	// Advance to revision=2 via SaveDealWithObligations.
	r1.Status = "paid_awaiting_reveal"
	if err := db.SaveDealWithObligations(r1); err != nil {
		t.Fatalf("SaveDealWithObligations rev 1->2: %v", err)
	}
	r2, _ := db.GetDeal("d-fence")
	if r2.Revision != 2 {
		t.Fatalf("expected revision 2, got %d", r2.Revision)
	}

	// Stale writer still holding revision=1 MUST fail with ErrStaleDealRevision (DDIA Ch. 9 fencing token).
	stale := r1
	stale.Status = "expired"
	if err := db.SaveDealWithObligations(stale); !errors.Is(err, store.ErrStaleDealRevision) {
		t.Fatalf("expected ErrStaleDealRevision for stale revision=1, got %v", err)
	}

	// Settle at revision=2 -> revision=3.
	r2.Status = "settled"
	r2.CounterpartyPub = "02aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	r2.PriceSats = 25
	if err := db.SettleDealAndFulfillObligations(r2, nil, nil); err != nil {
		t.Fatalf("SettleDealAndFulfillObligations: %v", err)
	}

	// Attempting to regress a 'settled' deal to 'expired' (even with Revision=0 or Revision=99) MUST fail closed.
	if err := db.SaveDeal(store.DealRecord{DealID: "d-fence", Role: "buyer", Status: "expired", Revision: 99}); !errors.Is(err, store.ErrStaleDealRevision) {
		t.Fatalf("expected ErrStaleDealRevision preventing settled->expired regression, got %v", err)
	}
	cur, _ := db.GetDeal("d-fence")
	if cur.Status != "settled" {
		t.Fatalf("settled deal regressed to %q", cur.Status)
	}

	// ProjectSettledDealsBatch MUST be idempotent for already-settled deals without regressing status.
	if err := db.ProjectSettledDealsBatch([]store.DealRecord{{
		DealID:          "d-fence",
		Role:            "buyer",
		Status:          "settled",
		CounterpartyPub: r2.CounterpartyPub,
		PriceSats:       25,
	}}); err != nil {
		t.Fatalf("ProjectSettledDealsBatch: %v", err)
	}
	afterBatch, _ := db.GetDeal("d-fence")
	if afterBatch.Status != "settled" {
		t.Fatalf("expected settled status preserved after ProjectSettledDealsBatch, got %+v", afterBatch)
	}
}
