package verifycore_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/verifycore"
)

func locateGoWasmExecJS(t *testing.T) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	goroot := strings.TrimSpace(string(out))
	for _, rel := range []string{
		filepath.Join("lib", "wasm", "wasm_exec.js"),
		filepath.Join("misc", "wasm", "wasm_exec.js"),
	} {
		cand := filepath.Join(goroot, rel)
		if _, sErr := os.Stat(cand); sErr == nil {
			return cand
		}
	}
	t.Fatalf("wasm_exec.js not found under GOROOT=%s", goroot)
	return ""
}

func mutateZipFileEntry(t *testing.T, rawZip []byte, matchSuffix string, fn func([]byte) []byte) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(rawZip), int64(len(rawZip)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mutated := false
	for _, f := range zr.File {
		rc, oErr := f.Open()
		if oErr != nil {
			t.Fatal(oErr)
		}
		data, rErr := io.ReadAll(rc)
		_ = rc.Close()
		if rErr != nil {
			t.Fatal(rErr)
		}
		if strings.HasSuffix(f.Name, matchSuffix) {
			data = fn(data)
			mutated = true
		}
		hdr := f.FileHeader
		w, cErr := zw.CreateHeader(&hdr)
		if cErr != nil {
			t.Fatal(cErr)
		}
		if _, wErr := w.Write(data); wErr != nil {
			t.Fatal(wErr)
		}
	}
	if !mutated {
		t.Fatalf("no zip entry matching suffix %q found", matchSuffix)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestWASMDifferentialParity compiles `./cmd/verifywasm` (`GOOS=js GOARCH=wasm`) and runs it inside
// Node.js alongside native Go `internal/verifycore` across valid and tampered Law Book `.zip`,
// Space `.zip`, and `.receipt.json` corpora, asserting 100% verdict parity (Checklist #2 — Trail of Bits).
func TestWASMDifferentialParity(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available in PATH")
	}
	wasmExecJS := locateGoWasmExecJS(t)
	tmp := t.TempDir()
	wasmPath := filepath.Join(tmp, "verifycore.wasm")

	buildCmd := exec.CommandContext(context.Background(), "go", "build", "-trimpath", "-ldflags=-s -w", "-o", wasmPath, "github.com/kryptokrates/nektar/cmd/verifywasm") //nolint:gosec // controlled test build of cmd/verifywasm
	buildCmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, bErr := buildCmd.CombinedOutput(); bErr != nil {
		t.Fatalf("build verifycore.wasm failed: %v\nout=%s", bErr, string(out))
	}

	// 1. Build signed Law Book .zip (PROVEN + UNPROVABLE + tampered).
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())
	lawZip, _, err := verifycore.ExportLawBookZip(verifycore.LawBookZipInput{
		Shard: "parity-law",
		FactsByTier: map[int][]string{
			0:  {`revoked("agent-revoked")`},
			25: {`asserted_fact("limit:eur", 5000, 1)`, `role("agent-ok", "trader")`, `req("agent-ok", 3200)`},
		},
		RulesByTier: map[int][]string{
			25: {`approved(A, Amt) :- req(A, Amt), role(A, "trader"), active_fact("limit:eur", Max, _), :le(Amt, Max), !revoked(A).`},
		},
		IssuerPubHex: pubHex,
		SignDigest: func(d []byte) ([]byte, error) {
			sig, sErr := priv.Sign(d)
			if sErr != nil {
				return nil, sErr
			}
			return sig.Serialize(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	lawZipTampered := mutateZipFileEntry(t, lawZip, "tier_25.mg", func(b []byte) []byte {
		return []byte(strings.Replace(string(b), "5000", "99999", 1))
	})
	lawZipConflict, _, err := verifycore.ExportLawBookZip(verifycore.LawBookZipInput{
		Shard: "parity-conflict",
		FactsByTier: map[int][]string{
			0: {`account_state("acct-1", "active")`, `account_state("acct-1", "frozen")`},
		},
		RulesByTier: map[int][]string{
			0: {`ontology_conflict(X, "disjoint", "status") :- account_state(X, "frozen"), account_state(X, "active").`},
		},
		IssuerPubHex: pubHex,
		SignDigest: func(d []byte) ([]byte, error) {
			sig, sErr := priv.Sign(d)
			if sErr != nil {
				return nil, sErr
			}
			return sig.Serialize(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Build signed Space .zip (valid + tampered + RFC-4998 evidence renewal + tampered renewal).
	spaceZip := buildSeedSpaceArchiveZip(t)
	spaceZipTampered := mutateZipFileEntry(t, spaceZip, "fix.md", func(b []byte) []byte {
		return append(b, []byte("\nFORGED LINE")...)
	})
	spaceSum := sha256.Sum256(spaceZip)
	renewRec := verifycore.ArchiveRenewalRecord{
		Version:            1,
		Format:             verifycore.ArchiveRenewalFormatV1,
		PriorArchiveSHA256: hex.EncodeToString(spaceSum[:]),
		PriorFormat:        verifycore.ArchiveFormatV2,
		RenewedAtUnix:      1766500000,
		Reason:             "evidence_renewal",
		SignerPub:          pubHex,
	}
	rDig, err := verifycore.ArchiveRenewalDigest(renewRec)
	if err != nil {
		t.Fatal(err)
	}
	rSig, err := priv.Sign(rDig)
	if err != nil {
		t.Fatal(err)
	}
	renewRec.Signature = hex.EncodeToString(rSig.Serialize())
	spaceZipRenewed, err := verifycore.BuildRenewedSpaceArchive(spaceZip, renewRec)
	if err != nil {
		t.Fatal(err)
	}
	spaceZipRenewedTampered := mutateZipFileEntry(t, spaceZipRenewed, "prior-archive.zip", func(b []byte) []byte {
		cp := append([]byte(nil), b...)
		cp[len(cp)-1] ^= 0xff
		return cp
	})

	// Native Go ground-truth verdicts:
	goLawProven, err := verifycore.ReplayQueryAgainstLawBookZip(lawZip, `approved("agent-ok", 3200)`, pubHex)
	if err != nil {
		t.Fatal(err)
	}
	goLawUnprov, err := verifycore.ReplayQueryAgainstLawBookZip(lawZip, `approved("agent-ok", 9999)`, pubHex)
	if err != nil {
		t.Fatal(err)
	}
	_, goLawTamperErr := verifycore.ReplayQueryAgainstLawBookZip(lawZipTampered, `approved("agent-ok", 3200)`, pubHex)
	_, goLawConflictErr := verifycore.VerifyLawBookZip(lawZipConflict, pubHex)

	goSpaceOK, err := verifycore.VerifySpaceArchive(context.Background(), spaceZip, verifycore.ArchiveVerifyOptions{OfflineStructural: true})
	if err != nil {
		t.Fatal(err)
	}
	goSpaceBad, _ := verifycore.VerifySpaceArchive(context.Background(), spaceZipTampered, verifycore.ArchiveVerifyOptions{OfflineStructural: true})
	goSpaceRenewed, err := verifycore.VerifySpaceArchive(context.Background(), spaceZipRenewed, verifycore.ArchiveVerifyOptions{OfflineStructural: true})
	if err != nil {
		t.Fatal(err)
	}
	goSpaceRenewedBad, _ := verifycore.VerifySpaceArchive(context.Background(), spaceZipRenewedTampered, verifycore.ArchiveVerifyOptions{OfflineStructural: true})

	// Run identical corpus inside verifycore.wasm under Node.js!
	corpusJSON, err := json.Marshal(map[string]string{
		"lawZipB64":               base64.StdEncoding.EncodeToString(lawZip),
		"lawTamperedB64":          base64.StdEncoding.EncodeToString(lawZipTampered),
		"lawConflictB64":          base64.StdEncoding.EncodeToString(lawZipConflict),
		"pubHex":                  pubHex,
		"queryProven":             `approved("agent-ok", 3200)`,
		"queryUnprovable":         `approved("agent-ok", 9999)`,
		"spaceZipB64":             base64.StdEncoding.EncodeToString(spaceZip),
		"spaceTamperedB64":        base64.StdEncoding.EncodeToString(spaceZipTampered),
		"spaceRenewedB64":         base64.StdEncoding.EncodeToString(spaceZipRenewed),
		"spaceRenewedTamperedB64": base64.StdEncoding.EncodeToString(spaceZipRenewedTampered),
		"badReceiptPayload":       `{"not":"a-valid-bundle"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	corpusFile := filepath.Join(tmp, "corpus.json")
	if err := os.WriteFile(corpusFile, corpusJSON, 0o600); err != nil {
		t.Fatal(err)
	}

	driverJS := filepath.Join(tmp, "run_wasm_parity.js")
	script := `const fs = require('fs');
const { webcrypto } = require('crypto');
if (!globalThis.crypto) globalThis.crypto = webcrypto;
require(process.argv[2]);
(async () => {
  const go = new Go();
  const wasmBytes = fs.readFileSync(process.argv[3]);
  const { instance } = await WebAssembly.instantiate(wasmBytes, go.importObject);
  go.run(instance);
  const c = JSON.parse(fs.readFileSync(process.argv[4], 'utf8'));
  const out = {
    info: JSON.parse(globalThis.nektarVerifierInfo()),
    lawProven: JSON.parse(globalThis.nektarVerifyLawBook(c.lawZipB64, c.queryProven, c.pubHex)),
    lawUnprovable: JSON.parse(globalThis.nektarVerifyLawBook(c.lawZipB64, c.queryUnprovable, c.pubHex)),
    lawTampered: JSON.parse(globalThis.nektarVerifyLawBook(c.lawTamperedB64, c.queryProven, c.pubHex)),
    lawConflict: JSON.parse(globalThis.nektarVerifyLawBook(c.lawConflictB64, '', c.pubHex)),
    spaceValid: JSON.parse(globalThis.nektarVerifyArchive(c.spaceZipB64)),
    spaceTampered: JSON.parse(globalThis.nektarVerifyArchive(c.spaceTamperedB64)),
    spaceRenewed: JSON.parse(globalThis.nektarVerifyArchive(c.spaceRenewedB64)),
    spaceRenewedTampered: JSON.parse(globalThis.nektarVerifyArchive(c.spaceRenewedTamperedB64)),
    badReceipt: JSON.parse(globalThis.nektarVerifyReceipt(c.badReceiptPayload)),
  };
  process.stdout.write(JSON.stringify(out));
  process.exit(0);
})().catch(e => { console.error(e); process.exit(1); });
`
	if err := os.WriteFile(driverJS, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	runCmd := exec.CommandContext(context.Background(), nodeBin, driverJS, wasmExecJS, wasmPath, corpusFile) //nolint:gosec // controlled local Node WASM parity runner
	rawOut, rErr := runCmd.CombinedOutput()
	if rErr != nil {
		t.Fatalf("node WASM runner failed: %v\nout=%s", rErr, string(rawOut))
	}

	var wasmOut struct {
		LawProven     struct{ OK, Entailed bool; Verdict string } `json:"lawProven"`
		LawUnprovable struct{ OK, Entailed bool; Verdict string } `json:"lawUnprovable"`
		LawTampered   struct{ OK bool }                           `json:"lawTampered"`
		LawConflict   struct{ OK bool }                           `json:"lawConflict"`
		SpaceValid           struct{ OK bool; Verdict, Finality, LatencyNote, TruthNote string } `json:"spaceValid"`
		SpaceTampered        struct{ OK bool; Verdict string }                                   `json:"spaceTampered"`
		SpaceRenewed         struct{ OK bool; Verdict, Finality string; RenewalsVerified int }   `json:"spaceRenewed"`
		SpaceRenewedTampered struct{ OK bool; Verdict string }                                   `json:"spaceRenewedTampered"`
		BadReceipt           struct{ OK bool; Verdict, TruthNote string }                        `json:"badReceipt"`
	}
	if err := json.Unmarshal(rawOut, &wasmOut); err != nil {
		t.Fatalf("decode WASM JSON output: %v\nraw=%s", err, string(rawOut))
	}

	if wasmOut.LawProven.Entailed != goLawProven.Entailed || wasmOut.LawProven.Verdict != goLawProven.Verdict {
		t.Fatalf("PROVEN LawBook mismatch: wasm=%+v vs go=%+v", wasmOut.LawProven, goLawProven)
	}
	if wasmOut.LawUnprovable.Entailed != goLawUnprov.Entailed || wasmOut.LawUnprovable.Verdict != goLawUnprov.Verdict {
		t.Fatalf("UNPROVABLE LawBook mismatch: wasm=%+v vs go=%+v", wasmOut.LawUnprovable, goLawUnprov)
	}
	if wasmOut.LawTampered.OK != (goLawTamperErr == nil) {
		t.Fatalf("Tampered LawBook mismatch: wasm.OK=%v vs goErr=%v", wasmOut.LawTampered.OK, goLawTamperErr)
	}
	if wasmOut.LawConflict.OK != (goLawConflictErr == nil) || wasmOut.LawConflict.OK {
		t.Fatalf("Contradictory LawBook must be rejected identically by Go and WASM: wasm.OK=%v goErr=%v", wasmOut.LawConflict.OK, goLawConflictErr)
	}
	if wasmOut.SpaceValid.OK != goSpaceOK.OK || wasmOut.SpaceValid.Finality != goSpaceOK.Finality || wasmOut.SpaceValid.LatencyNote == "" || wasmOut.SpaceValid.TruthNote == "" {
		t.Fatalf("Valid Space .zip mismatch: wasm=%+v vs go=%+v", wasmOut.SpaceValid, goSpaceOK)
	}
	if wasmOut.SpaceTampered.OK != (goSpaceBad != nil && goSpaceBad.OK) {
		t.Fatalf("Tampered Space .zip mismatch: wasm=%+v vs go=%+v", wasmOut.SpaceTampered, goSpaceBad)
	}
	if wasmOut.SpaceRenewed.OK != goSpaceRenewed.OK || wasmOut.SpaceRenewed.RenewalsVerified != 1 {
		t.Fatalf("Renewed Space .zip mismatch: wasm=%+v vs go=%+v", wasmOut.SpaceRenewed, goSpaceRenewed)
	}
	if wasmOut.SpaceRenewedTampered.OK || (goSpaceRenewedBad != nil && goSpaceRenewedBad.OK) {
		t.Fatalf("Tampered renewed Space .zip must be rejected by both Go and WASM: wasm=%+v go=%+v", wasmOut.SpaceRenewedTampered, goSpaceRenewedBad)
	}
	if wasmOut.BadReceipt.OK || wasmOut.BadReceipt.Verdict != "red" || wasmOut.BadReceipt.TruthNote == "" {
		t.Fatalf("Malformed receipt must be rejected with TruthNote in WASM: %+v", wasmOut.BadReceipt)
	}
}
