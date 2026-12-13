// Package artifactsig verifies Nektar domain-separated artifact signatures (BRC-100 / BRC-43
// protocol [1, "nektar"], key "artifact", counterparty anyone) without importing the LightBSV
// overlay stack. It is the single implementation used by internal/bstack (VerifyArtifactRaw) and the
// SQLite-free offline receipt verifier (internal/verifycore, including its js/wasm browser build).
package artifactsig

import (
	"context"
	"errors"
	"sync"

	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar/internal/core"
)

const (
	// ProtocolName is the BRC-43 protocol name for Nektar artifact signatures.
	ProtocolName = "nektar"
	// KeyID is the BRC-43 key identifier for Nektar artifact signatures.
	KeyID = "artifact"
	// Originator is the BRC-100 originator label used for verification calls.
	Originator = "nektar"
)

// Protocol is the BRC-43 protocol descriptor ([1, "nektar"]).
var Protocol = sdkwallet.Protocol{SecurityLevel: sdkwallet.SecurityLevelEveryApp, Protocol: ProtocolName}

var anyoneProtoWallet = sync.OnceValues(func() (*sdkwallet.ProtoWallet, error) {
	return sdkwallet.NewProtoWallet(sdkwallet.ProtoWalletArgs{Type: sdkwallet.ProtoWalletArgsTypeAnyone})
})

// VerifyRaw verifies sigHex over DSHA256(tag || canonCBOR) by pubHex, accepting either a direct
// identity-key signature or a BRC-42 derived artifact-key signature (counterparty anyone).
func VerifyRaw(pubHex, sigHex string, tag, canonCBOR []byte) error {
	if len(tag) == 0 || len(canonCBOR) == 0 {
		return errors.New("bstack: domain tag and canonical CBOR required")
	}
	digest := core.DSHA256(core.Concat(tag, canonCBOR))
	if err := core.FastVerifyStrictHex(pubHex, sigHex, digest); err == nil {
		return nil
	} else if errors.Is(err, core.ErrNonCanonicalPubKey) || errors.Is(err, core.ErrNonCanonicalDER) || errors.Is(err, core.ErrHighSSignature) {
		return err
	}
	pub, _, err := core.ParseStrictCompressedPubKey(pubHex)
	if err != nil {
		return err
	}
	sig, err := core.ParseStrictLowSDER(sigHex)
	if err != nil {
		return err
	}
	anyone, err := anyoneProtoWallet()
	if err != nil {
		return errors.New("bstack: artifact signature invalid")
	}
	vres, vErr := anyone.VerifySignature(context.Background(), sdkwallet.VerifySignatureArgs{
		EncryptionArgs: sdkwallet.EncryptionArgs{
			ProtocolID:   Protocol,
			KeyID:        KeyID,
			Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeOther, Counterparty: pub},
		},
		Data:      digest,
		Signature: sig,
	}, Originator)
	if vErr != nil || vres == nil || !vres.Valid {
		return errors.New("bstack: artifact signature invalid")
	}
	return nil
}
