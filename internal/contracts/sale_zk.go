//go:build zk

package contracts

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/lightwebinc/bcommon/keyed"

	"github.com/kryptokrates/nektar/internal/zk/aead"
)

func sealSaleOfferCiphertext(k [32]byte, salt [keyed.SaltLen]byte, ctMode string, plaintext, existing []byte) ([]byte, error) {
	if len(existing) > 0 {
		return existing, nil
	}
	switch ctMode {
	case "", aead.CiphertextModeBRC369:
		return keyed.SealSegment(k, salt, plaintext)
	case aead.CiphertextModeCompact:
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		sc, err := aead.SealCompact(k, salt, nonce, plaintext)
		if err != nil {
			return nil, err
		}
		return sc.MarshalBinary(), nil
	case aead.CiphertextModeVolumetric:
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		sv, err := aead.SealVolumetric(k, salt, nonce, plaintext)
		if err != nil {
			return nil, err
		}
		return sv.MarshalBinary(), nil
	default:
		return nil, fmt.Errorf("sale: unsupported ciphertextMode %q", ctMode)
	}
}

func openSaleOfferCiphertext(k [32]byte, salt [keyed.SaltLen]byte, offer KeyedSaleOffer, ct []byte) ([]byte, error) {
	switch offer.CiphertextMode {
	case "", aead.CiphertextModeBRC369:
		return keyed.OpenSegment(k, salt, ct)
	case aead.CiphertextModeCompact:
		cc, uErr := aead.UnmarshalCompactCiphertext(ct)
		if uErr != nil {
			return nil, fmt.Errorf("sale: decode compact poseidon2 ciphertext: %w", uErr)
		}
		if cc.Salt4 != salt {
			return nil, errors.New("sale: compact poseidon2 salt mismatch")
		}
		return aead.OpenCompact(k, cc)
	case aead.CiphertextModeVolumetric:
		vc, uErr := aead.UnmarshalVolumetricCiphertext(ct)
		if uErr != nil {
			return nil, fmt.Errorf("sale: decode volumetric poseidon2 ciphertext: %w", uErr)
		}
		if vc.Salt4 != salt {
			return nil, errors.New("sale: volumetric poseidon2 salt mismatch")
		}
		var expectedPlainRoot fr.Element
		if strings.TrimSpace(offer.ExpectedPlainRootHex) != "" {
			rootBytes, rErr := hex.DecodeString(strings.TrimSpace(offer.ExpectedPlainRootHex))
			if rErr != nil || len(rootBytes) != 32 {
				return nil, errors.New("sale: invalid expectedPlainRootHex")
			}
			if err := expectedPlainRoot.SetBytesCanonical(rootBytes); err != nil {
				return nil, fmt.Errorf("sale: non-canonical expectedPlainRootHex: %w", err)
			}
		}
		plain, fraud, oErr := aead.OpenVolumetric(k, vc, expectedPlainRoot)
		if oErr != nil {
			if fraud != nil {
				return nil, fmt.Errorf("sale: volumetric poseidon2 chunk fraud (chunk=%d): %w", fraud.ChunkIndex, oErr)
			}
			return nil, oErr
		}
		return plain, nil
	default:
		return nil, fmt.Errorf("sale: unsupported ciphertextMode %q", offer.CiphertextMode)
	}
}
