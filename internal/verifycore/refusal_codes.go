package verifycore

import "strings"

// Standardized machine-readable refusal codes emitted by `nektar verify` and `nektar gate`.
// Exit codes follow a deterministic Unix convention:
//   - 0: verified / allowed
//   - 2: REFUSED-POLICY (policy/guardrail/forbid denial)
//   - 3: REFUSED-SIG | REFUSED-BUMP | REFUSED-TRAJECTORY | REFUSED-RETRACTED |
//     REFUSED-TAMPERED | REFUSED-REPLAY | REFUSED-PARSE | REFUSED-NETWORK
//   - 4: REFUSED-UNTRUSTED (signer key/handle/policy root mismatch)
const (
	RefusalSig                 = "REFUSED-SIG"
	RefusalBump                = "REFUSED-BUMP"
	RefusalReorgedBranch       = "REFUSED-REORGED-BRANCH"
	RefusalTrajectory          = "REFUSED-TRAJECTORY"
	RefusalTruncatedTrajectory = "REFUSED-TRUNCATED-TRAJECTORY"
	RefusalPolicy              = "REFUSED-POLICY"
	RefusalRetracted           = "REFUSED-RETRACTED"
	RefusalTampered            = "REFUSED-TAMPERED"
	RefusalUntrusted           = "REFUSED-UNTRUSTED"
	RefusalReplay              = "REFUSED-REPLAY"
	RefusalParse               = "REFUSED-PARSE"
	RefusalNetwork             = "REFUSED-NETWORK"
)

// ClassifyRefusalCode maps one or more verification error/reason strings to a canonical
// machine-readable REFUSED-* token. Returns "" if all inputs are empty.
func ClassifyRefusalCode(reasons ...string) string {
	joined := strings.ToLower(strings.TrimSpace(strings.Join(reasons, " | ")))
	if joined == "" {
		return ""
	}
	switch {
	case strings.Contains(joined, "retracted") || strings.Contains(joined, "utxo spent") || strings.Contains(joined, "witness spent"):
		return RefusalRetracted
	case strings.Contains(joined, "untrusted") ||
		strings.Contains(joined, "issuer pubkey") ||
		strings.Contains(joined, "expected issuer") ||
		strings.Contains(joined, "genesis") ||
		strings.Contains(joined, "handle") && strings.Contains(joined, "mismatch") ||
		strings.Contains(joined, "trusted policy") ||
		strings.Contains(joined, "pinned"):
		return RefusalUntrusted
	case strings.Contains(joined, "network") && (strings.Contains(joined, "mismatch") || strings.Contains(joined, "cross-network")):
		return RefusalNetwork
	case strings.Contains(joined, "reorg") || strings.Contains(joined, "orphaned"):
		return RefusalReorgedBranch
	case strings.Contains(joined, "trajectory") &&
		(strings.Contains(joined, "truncat") ||
			strings.Contains(joined, "session_end") ||
			strings.Contains(joined, "unsealed") ||
			strings.Contains(joined, "broken trace chain")):
		return RefusalTruncatedTrajectory
	case strings.Contains(joined, "trajectory") ||
		strings.Contains(joined, "unfaithful") ||
		strings.Contains(joined, "untested") ||
		strings.Contains(joined, "chronological"):
		return RefusalTrajectory
	case strings.Contains(joined, "forbid") ||
		strings.Contains(joined, "policy") ||
		strings.Contains(joined, "denied") ||
		strings.Contains(joined, "guardrail"):
		return RefusalPolicy
	case strings.Contains(joined, "replay"):
		return RefusalReplay
	case strings.Contains(joined, "bump") ||
		strings.Contains(joined, "merkle") ||
		strings.Contains(joined, "spv") ||
		strings.Contains(joined, "header") ||
		strings.Contains(joined, "beef") ||
		strings.Contains(joined, "unanchored"):
		return RefusalBump
	case strings.Contains(joined, "signature") ||
		strings.Contains(joined, "ecdsa") ||
		strings.Contains(joined, "authorship") ||
		strings.Contains(joined, "sig "):
		return RefusalSig
	case strings.Contains(joined, "tamper") ||
		strings.Contains(joined, "hash mismatch") ||
		strings.Contains(joined, "digest mismatch") ||
		strings.Contains(joined, "truthnote") ||
		strings.Contains(joined, "checksum") ||
		strings.Contains(joined, "root mismatch"):
		return RefusalTampered
	case strings.Contains(joined, "parse") ||
		strings.Contains(joined, "decode") ||
		strings.Contains(joined, "invalid json") ||
		strings.Contains(joined, "open zip") ||
		strings.Contains(joined, "truncated") ||
		strings.Contains(joined, "missing "):
		return RefusalParse
	default:
		return RefusalTampered
	}
}

// ExitCodeForRefusal returns the standardized CLI exit code for a REFUSED-* token.
func ExitCodeForRefusal(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "":
		return 0
	case RefusalPolicy:
		return 2
	case RefusalUntrusted:
		return 4
	default:
		return 3
	}
}
