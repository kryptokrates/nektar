//go:build !zk

package contracts

import (
	"fmt"

	"github.com/lightwebinc/bcommon/keyed"
)

const ciphertextModeBRC369 = "brc369"

func sealSaleOfferCiphertext(k [32]byte, salt [keyed.SaltLen]byte, ctMode string, plaintext, existing []byte) ([]byte, error) {
	if len(existing) > 0 {
		return existing, nil
	}
	switch ctMode {
	case "", ciphertextModeBRC369:
		return keyed.SealSegment(k, salt, plaintext)
	default:
		return nil, fmt.Errorf("sale: ciphertextMode %q requires experimental ZK build (-tags zk)", ctMode)
	}
}

func openSaleOfferCiphertext(k [32]byte, salt [keyed.SaltLen]byte, offer KeyedSaleOffer, ct []byte) ([]byte, error) {
	switch offer.CiphertextMode {
	case "", ciphertextModeBRC369:
		return keyed.OpenSegment(k, salt, ct)
	default:
		return nil, fmt.Errorf("sale: ciphertextMode %q requires experimental ZK build (-tags zk)", offer.CiphertextMode)
	}
}
