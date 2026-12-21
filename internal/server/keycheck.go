package server

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
)

// KeyShape classifies a configured key value without ever echoing the raw value back.
type KeyShape string

const (
	KeyShapeEmpty         KeyShape = "empty"
	KeyShapeCompressedPub KeyShape = "compressed_pubkey" // 02/03 + 64 hex on the secp256k1 curve: valid
	KeyShapePrivateHex    KeyShape = "private_key_hex"   // 64 hex: looks like a raw private key (danger)
	KeyShapeWIF           KeyShape = "wif_private_key"   // base58 WIF private key (danger)
	KeyShapeAddress       KeyShape = "address"           // base58 P2PKH/P2SH address (wrong kind of value)
	KeyShapeUncompressed  KeyShape = "uncompressed_pub"  // 04 + 128 hex (unsupported)
	KeyShapeInvalid       KeyShape = "invalid"
)

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func isBase58String(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune(base58Alphabet, r) {
			return false
		}
	}
	return true
}

// ClassifyKeyValue reports which kind of value was pasted into a public-key setting.
func ClassifyKeyValue(v string) KeyShape {
	s := strings.TrimSpace(v)
	if s == "" {
		return KeyShapeEmpty
	}
	lower := strings.ToLower(s)
	switch {
	case len(lower) == 66 && (strings.HasPrefix(lower, "02") || strings.HasPrefix(lower, "03")) && isHexString(lower):
		if _, _, err := core.ParseStrictCompressedPubKey(lower); err == nil {
			return KeyShapeCompressedPub
		}
		return KeyShapeInvalid
	case len(lower) == 64 && isHexString(lower):
		return KeyShapePrivateHex
	case len(lower) == 130 && strings.HasPrefix(lower, "04") && isHexString(lower):
		return KeyShapeUncompressed
	case isBase58String(s) && ((len(s) == 52 && strings.ContainsAny(s[:1], "KLc")) || (len(s) == 51 && strings.ContainsAny(s[:1], "59"))):
		return KeyShapeWIF
	case isBase58String(s) && len(s) >= 26 && len(s) <= 35 && strings.ContainsAny(s[:1], "123mn"):
		return KeyShapeAddress
	default:
		return KeyShapeInvalid
	}
}

// KeyShapeProblem returns a plain-English fix for envName, or "" if the value is valid or empty.
func KeyShapeProblem(envName string, shape KeyShape) string {
	switch shape {
	case KeyShapeEmpty, KeyShapeCompressedPub:
		return ""
	case KeyShapePrivateHex, KeyShapeWIF:
		return fmt.Sprintf("%s looks like a PRIVATE key. Remove it now and paste the PUBLIC key instead (66 hex characters starting with 02 or 03). Never put a private key in a setting.", envName)
	case KeyShapeAddress:
		return fmt.Sprintf("%s holds an address, not a public key. Paste the PUBLIC key instead (66 hex characters starting with 02 or 03).", envName)
	case KeyShapeUncompressed:
		return fmt.Sprintf("%s holds an uncompressed public key (starts with 04). Paste the compressed form (66 hex characters starting with 02 or 03).", envName)
	default:
		return fmt.Sprintf("%s is not a valid public key. Paste a compressed secp256k1 PUBLIC key (66 hex characters starting with 02 or 03).", envName)
	}
}

// OperatorKeyEnvProblems checks NEKTAR_OPERATOR_PUBKEY and every NEKTAR_ALLOWED_AGENT_PUBKEYS entry.
// It never includes the raw values in its messages, so a pasted private key is never logged.
func OperatorKeyEnvProblems() []string {
	var problems []string
	if msg := KeyShapeProblem("NEKTAR_OPERATOR_PUBKEY", ClassifyKeyValue(os.Getenv("NEKTAR_OPERATOR_PUBKEY"))); msg != "" {
		problems = append(problems, msg)
	}
	raw := strings.TrimSpace(os.Getenv("NEKTAR_ALLOWED_AGENT_PUBKEYS"))
	if raw == "" {
		return problems
	}
	idx := 0
	for part := range strings.SplitSeq(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		idx++
		name := fmt.Sprintf("NEKTAR_ALLOWED_AGENT_PUBKEYS entry #%d", idx)
		if msg := KeyShapeProblem(name, ClassifyKeyValue(p)); msg != "" {
			problems = append(problems, msg)
		}
	}
	return problems
}

// ValidateOperatorKeyEnv fails closed when any configured public-key setting is malformed.
func ValidateOperatorKeyEnv() error {
	problems := OperatorKeyEnvProblems()
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("refusing to start: %s", strings.Join(problems, " | "))
}
