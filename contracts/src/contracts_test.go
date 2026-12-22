package contracts

import (
	"testing"

	runar "github.com/icellan/runar/packages/runar-go"
)

func assertPanics(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected runar.Assert panic, but succeeded", name)
		}
	}()
	fn()
}

func TestNektarAnchorMethods(t *testing.T) {
	sig := runar.SignTestMessage(runar.Alice.PrivKey)
	pub := runar.Alice.PubKey
	pkh := runar.Hash160(pub)
	r0 := runar.Sha256("r0")
	rp0 := runar.Sha256("rp0")

	c := &NektarAnchor{
		MetaFlag:     runar.HexToBytes("4d455441"),
		GenesisOwner: pub,
		N:            1,
		Size:         10,
		R:            r0,
		Rp:           rp0,
		StateHash:    runar.Sha256("state0"),
		MmrRoot:      runar.Sha256("mmr0"),
		TagRprime:    runar.ByteString("nektar:rprime:v1"),
		OwnerPkh:     pkh,
	}
	c.Append(sig, pub, runar.Sha256("r1"), 20, runar.Sha256("meta1"), runar.Sha256("mmr1"))
	if len(c.Outputs()) != 1 {
		t.Fatalf("Append: expected 1 output, got %d", len(c.Outputs()))
	}

	// F-19: short newOwnerPkh must be rejected in Rotate.
	assertPanics(t, "short pkh rotate", func() {
		c.Rotate(sig, pub, runar.HexToBytes("010203"))
	})
	c.Rotate(sig, pub, runar.Hash160(runar.Bob.PubKey))
}

func TestNektarRelayBountyMethods(t *testing.T) {
	hopSig := runar.SignTestMessage(runar.Bob.PrivKey)
	hopPub := runar.Bob.PubKey
	hopPKH := runar.Hash160(hopPub)
	depositorPKH := runar.Hash160(runar.Alice.PubKey)

	envCommit := runar.Sha256("envelope-commit-v1")
	deliverySecret := runar.ByteString(runar.Sha256("delivery-secret-32-bytes"))
	tag := runar.HexToBytes("6e656b7461723a72656c61792d626f756e74793a7631")
	deliveryCommit := runar.Sha256(runar.Cat(tag, runar.Cat(envCommit, deliverySecret)))

	c := &NektarRelayBounty{
		HopPkh:         hopPKH,
		DepositorPkh:   depositorPKH,
		EnvelopeCommit: envCommit,
		DeliveryCommit: deliveryCommit,
		RefundAfter:    850000,
	}

	// Wrong delivery secret must fail Claim.
	assertPanics(t, "wrong delivery secret", func() {
		c.Claim(hopSig, hopPub, runar.ByteString(runar.Sha256("wrong-secret")))
	})

	// Wrong hop pubkey must fail Claim.
	assertPanics(t, "wrong hop pubkey", func() {
		c.Claim(runar.SignTestMessage(runar.Alice.PrivKey), runar.Alice.PubKey, deliverySecret)
	})

	// Valid Claim succeeds.
	c.Claim(hopSig, hopPub, deliverySecret)
}
