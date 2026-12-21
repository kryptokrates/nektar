package server

import (
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
)

func TestClassifyKeyValueAndValidateOperatorKeyEnv(t *testing.T) {
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	validPub := strings.ToLower(priv.PubKey().ToDERHex())
	privHex := strings.Repeat("ab", 32)
	offCurve := "02" + strings.Repeat("ff", 32)
	uncompressed := "04" + strings.Repeat("11", 64)
	wif := "K" + strings.Repeat("x", 51)
	wifUncompressed := "5" + strings.Repeat("x", 50)
	wifWrongLen := "K" + strings.Repeat("x", 50)
	address := "1" + strings.Repeat("A", 32)

	cases := []struct {
		in   string
		want KeyShape
	}{
		{"", KeyShapeEmpty},
		{validPub, KeyShapeCompressedPub},
		{strings.ToUpper(validPub), KeyShapeCompressedPub},
		{privHex, KeyShapePrivateHex},
		{offCurve, KeyShapeInvalid},
		{uncompressed, KeyShapeUncompressed},
		{wif, KeyShapeWIF},
		{wifUncompressed, KeyShapeWIF},
		{wifWrongLen, KeyShapeInvalid},
		{address, KeyShapeAddress},
		{"not-a-key", KeyShapeInvalid},
	}
	for _, tc := range cases {
		if got := ClassifyKeyValue(tc.in); got != tc.want {
			t.Errorf("ClassifyKeyValue(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Valid key and empty settings pass.
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", validPub)
	t.Setenv("NEKTAR_ALLOWED_AGENT_PUBKEYS", validPub+", ")
	if err := ValidateOperatorKeyEnv(); err != nil {
		t.Fatalf("expected valid keys to pass, got %v", err)
	}

	// A pasted private key must fail closed and must never be echoed back.
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", privHex)
	err = ValidateOperatorKeyEnv()
	if err == nil || !strings.Contains(err.Error(), "PRIVATE key") {
		t.Fatalf("expected PRIVATE key refusal, got %v", err)
	}
	if strings.Contains(err.Error(), privHex) {
		t.Fatalf("error message leaked the raw private key value")
	}

	// A bad allowed-agent entry is reported by position, without its value.
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", "")
	t.Setenv("NEKTAR_ALLOWED_AGENT_PUBKEYS", validPub+","+address)
	err = ValidateOperatorKeyEnv()
	if err == nil || !strings.Contains(err.Error(), "entry #2") || strings.Contains(err.Error(), address) {
		t.Fatalf("expected entry #2 address refusal without echo, got %v", err)
	}
}
