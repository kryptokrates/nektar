package verifycore

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"io"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
)

func TestR3LawBookZipExportVerifyTamperAndOfflineReplay(t *testing.T) {
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())

	zipBytes, man, err := ExportLawBookZip(LawBookZipInput{
		Shard: "compliance",
		FactsByTier: map[int][]string{
			0:  {`revoked("agent-bad")`, `predicate_schema("favourite_phone", "person", "smartphone")`},
			25: {`asserted_fact("tx_limit:eur", 5000, 1)`, `entity_role("agent-1", "trader")`, `request_spend("agent-1", "eur", 4000)`},
		},
		RulesByTier: map[int][]string{
			25: {`can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), entity_role(A, "trader"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).`},
		},
		PolicyRules: []string{
			`permit(P, "read", R) :- principal(P, L, _), resource(R, RL, _, _), :ge(L, RL).`,
			`forbid(P, "read", R) :- principal(P, _, _), resource(R, _, "restricted", _).`,
		},
		IssuerPubHex: pubHex,
		SignDigest: func(digest32 []byte) ([]byte, error) {
			sig, sErr := priv.Sign(digest32)
			if sErr != nil {
				return nil, sErr
			}
			return sig.Serialize(), nil
		},
	})
	if err != nil {
		t.Fatalf("ExportLawBookZip: %v", err)
	}
	if man.FactCount != 5 || man.RuleCount != 1 || man.PolicyRuleCount != 2 {
		t.Fatalf("unexpected manifest counts: %+v", man)
	}

	// 1. Offline verification succeeds with signature verified.
	ver, err := VerifyLawBookZip(zipBytes, pubHex)
	if err != nil || !ver.OK || !ver.SignatureVerified {
		t.Fatalf("VerifyLawBookZip failed: ver=%+v err=%v", ver, err)
	}

	// 2. Offline independent query replay: PROVEN for 4000, UNPROVABLE for 9000!
	repProven, err := ReplayQueryAgainstLawBookZip(zipBytes, `can_spend("agent-1", "eur", 4000)`, pubHex)
	if err != nil || !repProven.Entailed || repProven.Verdict != "PROVEN" {
		t.Fatalf("expected PROVEN replay, got %+v err=%v", repProven, err)
	}
	repUnprovable, err := ReplayQueryAgainstLawBookZip(zipBytes, `can_spend("agent-1", "eur", 9000)`, pubHex)
	if err != nil || repUnprovable.Entailed || repUnprovable.Verdict != "UNPROVABLE" {
		t.Fatalf("expected UNPROVABLE replay, got %+v err=%v", repUnprovable, err)
	}

	// 3. Adversarial tamper: alter one line inside facts/tier_25.mg -> MUST FAIL CLOSED!
	tamperedZip := tamperZipEntry(t, zipBytes, "facts/tier_25.mg", func(orig []byte) []byte {
		return []byte(strings.Replace(string(orig), "5000", "999999", 1))
	})
	if _, err := VerifyLawBookZip(tamperedZip, pubHex); err == nil {
		t.Fatal("SECURITY FAILURE: tampered facts/tier_25.mg passed VerifyLawBookZip!")
	}
}

func tamperZipEntry(t *testing.T, rawZip []byte, target string, fn func([]byte) []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if f.Name == target {
			data = fn(data)
		}
		w, err := zw.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
