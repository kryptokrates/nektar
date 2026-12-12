// Command signsums signs a release SHA256SUMS file with the Ed25519 release key and prints the
// hex-encoded detached signature to stdout (consumed as SHA256SUMS.ed25519 by `nektar ops upgrade`
// and `nektar version --verify-sums`).
//
// Usage (CI only):
//
//	ED25519_PRIV_HEX=<32-byte seed or 64-byte private key, hex> go run ./tools/signsums SHA256SUMS > SHA256SUMS.ed25519
package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Getenv("ED25519_PRIV_HEX"), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "signsums:", err)
		os.Exit(1)
	}
}

func run(args []string, privHex string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: signsums <SHA256SUMS>")
	}
	priv, err := parsePrivateKey(privHex)
	if err != nil {
		return err
	}
	sums, err := os.ReadFile(args[0]) //nolint:gosec // CI-provided release artifact path
	if err != nil {
		return fmt.Errorf("read %s: %w", args[0], err)
	}
	if len(sums) == 0 {
		return fmt.Errorf("%s is empty", args[0])
	}
	_, err = fmt.Fprintln(out, signHex(priv, sums))
	return err
}

func parsePrivateKey(privHex string) (ed25519.PrivateKey, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(privHex))
	if err != nil {
		return nil, fmt.Errorf("ED25519_PRIV_HEX is not valid hex: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("ED25519_PRIV_HEX must be %d-byte seed or %d-byte private key, got %d bytes",
			ed25519.SeedSize, ed25519.PrivateKeySize, len(raw))
	}
}

func signHex(priv ed25519.PrivateKey, msg []byte) string {
	return hex.EncodeToString(ed25519.Sign(priv, msg))
}
