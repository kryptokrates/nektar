package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/buildinfo"
)

func TestSignsumsRoundTripsThroughBuildinfoVerifier(t *testing.T) {
	seed := bytes.Repeat([]byte{0x42}, ed25519.SeedSize)
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)

	sumsPath := filepath.Join(t.TempDir(), "SHA256SUMS")
	sums := []byte("abc123  nektar-linux-amd64.tar.gz\n")
	if err := os.WriteFile(sumsPath, sums, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, keyHex := range map[string]string{
		"seed":    hex.EncodeToString(seed),
		"privkey": hex.EncodeToString(ed25519.NewKeyFromSeed(seed)),
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := run([]string{sumsPath}, keyHex, &out); err != nil {
				t.Fatalf("run: %v", err)
			}
			if err := buildinfo.VerifyChecksumsWithKey(pub, sums, out.Bytes()); err != nil {
				t.Fatalf("signature rejected by buildinfo verifier: %v", err)
			}
			tampered := append([]byte{}, sums...)
			tampered[0] ^= 1
			if err := buildinfo.VerifyChecksumsWithKey(pub, tampered, out.Bytes()); err == nil {
				t.Fatal("tampered SHA256SUMS must fail verification")
			}
		})
	}
}

func TestSignsumsRejectsBadInput(t *testing.T) {
	sumsPath := filepath.Join(t.TempDir(), "SHA256SUMS")
	if err := os.WriteFile(sumsPath, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		args []string
		key  string
		want string
	}{
		"no args":    {nil, strings.Repeat("00", 32), "usage"},
		"bad hex":    {[]string{sumsPath}, "zz", "not valid hex"},
		"bad length": {[]string{sumsPath}, "0011", "must be"},
		"missing":    {[]string{sumsPath + ".nope"}, strings.Repeat("00", 32), "read"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := run(tc.args, tc.key, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}
