//go:build nektar_lite

package policy

import (
	"errors"

	"github.com/kryptokrates/nektar/internal/reasoning"
)

// CompilePolicyDAG is omitted from the nektar_lite browser verifier (which verifies pre-compiled
// Merkle-committed PolicyDAGProofs via VerifyPolicyDAGProof without embedding the Mangle ANTLR compiler).
func CompilePolicyDAG(_ []string) (*PolicyDAG, error) {
	reasoning.RecordMangleFullRequired()
	return nil, errors.New("policy: PolicyDAG compilation requires the full verifier")
}

// ProvePolicyDAGLevelIsolation is omitted from the nektar_lite browser verifier.
func ProvePolicyDAGLevelIsolation(_ *PolicyDAG) error {
	reasoning.RecordMangleFullRequired()
	return errors.New("policy: PolicyDAG static analysis requires the full verifier")
}
