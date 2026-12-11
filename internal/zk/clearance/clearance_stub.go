//go:build !zk

package clearance

import (
	"errors"
	"math/big"
)

var errClearanceZKDisabled = errors.New("zk/clearance: experimental ZK disabled in default build (rebuild with -tags zk)")

// KeyPair is a stub BabyJubjub keypair placeholder in builds without `-tags zk`.
type KeyPair struct{}

// PointAffine is a stub BabyJubjub point placeholder in builds without `-tags zk`.
type PointAffine struct{}

func GenerateKeyPair() (*KeyPair, error)              { return nil, errClearanceZKDisabled }
func SampleHolderSecret() (*big.Int, error)           { return nil, errClearanceZKDisabled }
func HolderKeyFromSecret(*big.Int) (PointAffine, error) { return PointAffine{}, errClearanceZKDisabled }
func Issue(*KeyPair, PointAffine, string, uint8, uint64) (*Credential, error) {
	return nil, errClearanceZKDisabled
}
