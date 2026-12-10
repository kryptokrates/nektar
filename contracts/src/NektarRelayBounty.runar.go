// NektarRelayBounty — zero-credit sender-funded L1 relay bounty covenant unlocked upon
// LightBSV bbr\x01 (boxrec.Receipt) delivery secret reveal, with consensus locktime RefundAfter.
//   - Claim(hopSig, hopPub, deliverySecret):
//     1. Verifies Hash160(hopPub) == HopPkh and CheckSig(hopSig, hopPub) so only the designated
//        relay Hub (or wildcard slot key holder) can claim this hop output (and can batch-sweep
//        multiple matured NektarRelayBounty inputs in a single transaction).
//     2. Verifies len(deliverySecret) == 32 and
//        SHA256("nektar:relay-bounty:v1" || EnvelopeCommit || deliverySecret) == DeliveryCommit,
//        which only the end recipient can reveal in bbr\x01 after decrypting the BRC-78 bbe\x01 envelope.
//   - Refund(sig, pubKey, txPreimage):
//     Enforces BIP-143 preimage, non-final sequence (< 0xffffffff), matching locktime domain
//     (< or >= 500_000_000) >= RefundAfter, Hash160(pubKey) == DepositorPkh, and CheckSig(sig, pubKey).
package contracts

import runar "github.com/icellan/runar/packages/runar-go"

type NektarRelayBounty struct {
	runar.SmartContract
	HopPkh         runar.ByteString   `runar:"readonly"`
	DepositorPkh   runar.ByteString   `runar:"readonly"`
	EnvelopeCommit runar.Sha256Digest `runar:"readonly"`
	DeliveryCommit runar.Sha256Digest `runar:"readonly"`
	RefundAfter    runar.Bigint       `runar:"readonly"`
}

// Claim sweeps the relay hop bounty after the recipient's bbr\x01 receipt reveals deliverySecret.
func (c *NektarRelayBounty) Claim(hopSig runar.Sig, hopPub runar.PubKey, deliverySecret runar.ByteString) {
	runar.Assert(runar.Len(c.HopPkh) == 20)
	runar.Assert(runar.Hash160(hopPub) == c.HopPkh)
	runar.Assert(runar.CheckSig(hopSig, hopPub))
	runar.Assert(runar.Len(c.EnvelopeCommit) == 32)
	runar.Assert(runar.Len(deliverySecret) == 32)
	// "nektar:relay-bounty:v1" = 6e656b7461723a72656c61792d626f756e74793a7631
	tag := runar.HexToBytes("6e656b7461723a72656c61792d626f756e74793a7631")
	runar.Assert(runar.Sha256(runar.Cat(tag, runar.Cat(c.EnvelopeCommit, deliverySecret))) == c.DeliveryCommit)
}

// Refund allows the sender (DepositorPkh) to reclaim unclaimed relay satoshis once RefundAfter elapses.
func (c *NektarRelayBounty) Refund(sig runar.Sig, pubKey runar.PubKey, txPreimage runar.SigHashPreimage) {
	runar.Assert(runar.CheckPreimage(txPreimage))
	runar.Assert(runar.Len(c.DepositorPkh) == 20)
	runar.Assert(runar.Hash160(pubKey) == c.DepositorPkh)
	runar.Assert(runar.CheckSig(sig, pubKey))
	lt := runar.ExtractLocktime(txPreimage)
	runar.Assert(runar.ExtractSequence(txPreimage) < 4294967295)
	if c.RefundAfter < 500000000 {
		runar.Assert(lt < 500000000)
		runar.Assert(lt >= c.RefundAfter)
	} else {
		runar.Assert(lt >= 500000000)
		runar.Assert(lt >= c.RefundAfter)
	}
}
