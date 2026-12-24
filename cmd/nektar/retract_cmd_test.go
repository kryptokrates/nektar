package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestExtractAndCheckArtifactRetracted_Receipt(t *testing.T) {
	txid := "1111111111111111111111111111111111111111111111111111111111111111"
	spendTx := "2222222222222222222222222222222222222222222222222222222222222222"

	dir := t.TempDir()

	// Receipt JSON (.receipt.json) containing an anchored ProofBundle.
	bundle := verifycore.AuditBundle{
		Version: 1,
		ReceiptProof: &contracts.ProofBundle{
			Anchor: contracts.AnchorLink{TxID: txid},
		},
	}
	rawBundle, err := json.Marshal(bundle)
	if err != nil {
		t.Fatalf("marshal bundle: %v", err)
	}
	receiptPath := filepath.Join(dir, "verdict.receipt.json")
	if err := os.WriteFile(receiptPath, rawBundle, 0o600); err != nil {
		t.Fatalf("write receipt: %v", err)
	}

	rRefs, rKind, err := extractArtifactOutpoints(receiptPath)
	if err != nil || rKind != "receipt.json" || len(rRefs) != 1 || rRefs[0].String() != txid+":0" {
		t.Fatalf("extract receipt outpoints: refs=%v kind=%q err=%v", rRefs, rKind, err)
	}

	// Mock spend checker returning spent=true -> MUST classify REFUSED-RETRACTED.
	spentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"txid": spendTx, "vin": 0})
	}))
	defer spentSrv.Close()

	rep, err := checkArtifactRetracted(context.Background(), receiptPath, "main", chain.SpendCheckOptions{
		BaseURLs:   []string{spentSrv.URL},
		HTTPClient: spentSrv.Client(),
	})
	if err != nil {
		t.Fatalf("checkArtifactRetracted: %v", err)
	}
	if !rep.Retracted || rep.RefusalCode != verifycore.RefusalRetracted {
		t.Fatalf("expected REFUSED-RETRACTED, got %+v", rep)
	}
	if len(rep.SpentOutpoints) != 1 || rep.SpentOutpoints[0].SpendingTxID != spendTx {
		t.Fatalf("expected spending tx %s, got %+v", spendTx, rep.SpentOutpoints)
	}

	// Verify cmdRetract --dry-run succeeds cleanly against the mock spend checker.
	t.Setenv("NEKTAR_SPEND_CHECK_URLS", spentSrv.URL)
	if err := cmdRetract([]string{"--dry-run", "--json", receiptPath}); err != nil {
		t.Fatalf("cmdRetract --dry-run failed: %v", err)
	}
}
