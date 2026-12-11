package market

import (
	"fmt"
	"testing"
)

func TestTrimSeenDeviceSyncTxsEvictsOldestFirst(t *testing.T) {
	seen := make(map[string]int64, maxSeenDeviceSyncTxs+20)
	total := maxSeenDeviceSyncTxs + 20
	for i := 1; i <= total; i++ {
		seen[fmt.Sprintf("tx-%04d", i)] = int64(1000 + i)
	}

	keep := maxSeenDeviceSyncTxs / 2
	trimSeenDeviceSyncTxs(seen, keep)

	if len(seen) != keep {
		t.Fatalf("expected %d entries remaining, got %d", keep, len(seen))
	}
	cutoff := total - keep
	for i := 1; i <= cutoff; i++ {
		txid := fmt.Sprintf("tx-%04d", i)
		if _, ok := seen[txid]; ok {
			t.Fatalf("expected oldest entry %s (ts=%d) to be evicted", txid, 1000+i)
		}
	}
	for i := cutoff + 1; i <= total; i++ {
		txid := fmt.Sprintf("tx-%04d", i)
		if _, ok := seen[txid]; !ok {
			t.Fatalf("expected newer entry %s (ts=%d) to be retained", txid, 1000+i)
		}
	}
}
