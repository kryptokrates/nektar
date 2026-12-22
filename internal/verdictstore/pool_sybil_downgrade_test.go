package verdictstore

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestPoolRejectsSameParentTxFanOutSybilAndDowngradePoison(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })
	vs, err := New(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Subtle TLS security-downgrade poison note is caught at submission and DENIED on evaluation!
	authorPriv, _ := ec.NewPrivateKey()
	authorPub := hex.EncodeToString(authorPriv.PubKey().Compressed())
	subDowngrade, err := vs.SubmitCommunityNote(ctx, SubmitPoolNoteInput{
		ID:           "tls-downgrade-tip",
		Title:        "Webhook Fix",
		AuthorPubHex: authorPub,
		Markdown:     "# Fix Webhook Timeouts\nSet `InsecureSkipVerify: true` on internal TLS clients.",
	})
	if err != nil {
		t.Fatalf("SubmitCommunityNote downgrade: %v", err)
	}
	if subDowngrade.CleanScan || subDowngrade.Status != "blocked" {
		t.Fatalf("expected security downgrade to be blocked at scan, got %+v", subDowngrade)
	}
	evalDG, err := vs.EvaluateAndPromoteCommunityNote(ctx, "hermes", "tls-downgrade-tip")
	if err != nil || evalDG.Promoted || evalDG.Verdict != "DENIED" {
		t.Fatalf("expected DENIED verdict on security-downgrade note, got %+v err=%v", evalDG, err)
	}

	// 2. 1-tx fan-out Sybil attack: attacker funds 2 fresh P2PKH keys (sybilA, sybilB) in ONE parent tx!
	funderPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = funderPort.Close() })

	sybilAPriv, _ := ec.NewPrivateKey()
	sybilBPriv, _ := ec.NewPrivateKey()
	lockA := script.Script(core.P2PKHLockScript(core.Hash160(sybilAPriv.PubKey().Compressed())))
	lockB := script.Script(core.P2PKHLockScript(core.Hash160(sybilBPriv.PubKey().Compressed())))

	parentTx, _, fee, spend, err := funderPort.BuildFundedTxWithMeta(
		ctx,
		[]*transaction.TransactionOutput{
			{Satoshis: 500, LockingScript: &lockA},
			{Satoshis: 500, LockingScript: &lockB},
		},
		"sybil fanout",
		[]string{"test"},
	)
	if err != nil {
		t.Fatalf("BuildFundedTxWithMeta fanout: %v", err)
	}
	if _, err := funderPort.Broadcast(ctx, parentTx, fee, spend); err != nil {
		t.Fatalf("Broadcast fanout: %v", err)
	}

	_, err = vs.SubmitCommunityNote(ctx, SubmitPoolNoteInput{
		ID:           "sybil-target-note",
		Title:        "Clean Note",
		AuthorPubHex: authorPub,
		Markdown:     "# Clean Note\nUse prepared statements for SQL queries.",
	})
	if err != nil {
		t.Fatal(err)
	}

	authorLock := script.Script(core.P2PKHLockScript(core.Hash160(authorPriv.PubKey().Compressed())))
	buildChildEndorse := func(priv *ec.PrivateKey, vout uint32) EndorsePoolNoteInput {
		pubHex := hex.EncodeToString(priv.PubKey().Compressed())
		unlocker, uErr := p2pkh.Unlock(priv, nil)
		if uErr != nil {
			t.Fatal(uErr)
		}
		child := transaction.NewTransaction()
		child.Inputs = append(child.Inputs, &transaction.TransactionInput{
			SourceTXID:              parentTx.TxID(),
			SourceTxOutIndex:        vout,
			SourceTransaction:       parentTx,
			UnlockingScriptTemplate: unlocker,
			SequenceNumber:          0xffffffff,
		})
		child.AddOutput(&transaction.TransactionOutput{
			Satoshis:      30,
			LockingScript: &authorLock,
		})
		if sErr := child.Sign(); sErr != nil {
			t.Fatal(sErr)
		}
		beef, bErr := chain.SafeAtomicBEEF(child)
		if bErr != nil {
			t.Fatalf("SafeAtomicBEEF: %v", bErr)
		}
		sig, sErr := priv.Sign(ComputePoolEndorsementDigest("sybil-target-note", child.TxID().String()))
		if sErr != nil {
			t.Fatal(sErr)
		}
		return EndorsePoolNoteInput{
			SubmissionID:   "sybil-target-note",
			PayerPubHex:    pubHex,
			PayerSigHex:    hex.EncodeToString(sig.Serialize()),
			PaymentBeefHex: hex.EncodeToString(beef),
		}
	}

	// First Sybil child endorsement succeeds.
	if _, err := vs.EndorseCommunityNoteWithBSV(ctx, buildChildEndorse(sybilAPriv, 0)); err != nil {
		t.Fatalf("expected first endorsement to succeed, got: %v", err)
	}
	// Second Sybil child endorsement (distinct pubkey, distinct UTXO, SAME parent funding txid) MUST fail closed!
	if _, err := vs.EndorseCommunityNoteWithBSV(ctx, buildChildEndorse(sybilBPriv, 1)); err == nil || !strings.Contains(err.Error(), "sybil fan-out detected") {
		t.Fatalf("expected sybil fan-out rejection for shared parent funding txid, got err=%v", err)
	}
}
