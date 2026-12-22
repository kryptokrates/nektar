//go:build js && wasm

// Command verifywasm is the browser build of Nektar's standalone .receipt.json verifier.
//
// It compiles internal/verifycore (the exact same verification code as `nektar verify` and
// POST /v1/verify/bundle) to js/wasm and exposes:
//
//	nektarVerifyReceipt(jsonText: string) -> string  // JSON-encoded result (see verifyResult)
//	nektarVerifierInfo() -> string                   // JSON {version, mode}
//
// Honesty: the browser cannot run the witnessed PoW block-header check that `nektar verify` performs
// against independent header sources, so this build runs STRUCTURAL verification (bundle hash,
// receipt signature, delegations, Merkle inclusion, grounding, claim/assertion proofs, revocation
// proofs) and reports headersVerified=false. Run `nektar verify receipt.json` for full SPV.
//
// Build: GOOS=js GOARCH=wasm CGO_ENABLED=0 go build -tags nektar_lite -trimpath -ldflags="-s -w" -o verifycore.wasm ./cmd/verifywasm
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"syscall/js"
	"time"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

type verifyResult struct {
	*verifycore.AuditBundleVerification
	Mode              string `json:"mode"`
	HeadersVerified   bool   `json:"headersVerified"`
	HeadersNote       string `json:"headersNote"`
	ElapsedMs         int64  `json:"elapsedMs"`
	ParseError        string `json:"parseError,omitempty"`
	Answer            string `json:"answer,omitempty"`
	Sources           []any  `json:"sources,omitempty"`
	NeedsFullVerifier bool   `json:"needsFullVerifier,omitempty"`
	Build             string `json:"build"`
}

const headersNote = "Structural check: bundle hash, signatures, Merkle inclusion and grounding verified in your browser. " +
	"Block headers were not checked here; run `nektar verify receipt.json` for full SPV against independent header sources."

func verifyReceipt(text string) string {
	t0 := time.Now()
	out := verifyResult{Mode: "structural", HeadersNote: headersNote, Build: buildName()}
	var bundle verifycore.AuditBundle
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &bundle); err != nil {
		out.AuditBundleVerification = &verifycore.AuditBundleVerification{Verdict: "red", Reason: "not a valid .receipt.json AuditBundle", TruthNote: receipt.TruthNote}
		out.ParseError = err.Error()
		return encode(out, t0)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ver, err := verifycore.VerifyAuditBundle(ctx, &bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil {
		ver = &verifycore.AuditBundleVerification{Verdict: "red", Reason: err.Error(), TruthNote: receipt.TruthNote}
	}
	out.AuditBundleVerification = ver
	out.Answer = bundle.Receipt.Answer
	for key, ev := range bundle.Citations {
		out.Sources = append(out.Sources, map[string]any{
			"key": key, "shard": ev.Shard, "seq": ev.Seq, "level": ev.Level,
			"text": string(ev.Data), "redacted": ev.RedactedPlaintext, "draft": ev.UnanchoredDraft,
			"leaf": ev.Leaf,
		})
	}
	return encode(out, t0)
}

func encode(out verifyResult, t0 time.Time) string {
	out.ElapsedMs = time.Since(t0).Milliseconds()
	b, err := json.Marshal(out)
	if err != nil {
		return `{"ok":false,"verdict":"red","reason":"internal encode error"}`
	}
	return string(b)
}

type archiveVerifyResult struct {
	*verifycore.ArchiveVerifyReport
	Mode            string `json:"mode"`
	HeadersVerified bool   `json:"headersVerified"`
	HeadersNote     string `json:"headersNote"`
	ElapsedMs       int64  `json:"elapsedMs"`
	Build           string `json:"build"`
}

const archiveHeadersNote = "Structural check: ZIP manifest SHA-256 digests, exporter signature, note/trace commitments, and Merkle/BEEF structure verified in your browser. " +
	"Block headers were not checked here; run `nektar verify space.zip` for full SPV against independent header sources."

func verifyArchiveBytes(raw []byte) string {
	t0 := time.Now()
	out := archiveVerifyResult{Mode: "structural", HeadersNote: archiveHeadersNote, Build: buildName()}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rep, err := verifycore.VerifySpaceArchive(ctx, raw, verifycore.ArchiveVerifyOptions{
		OfflineStructural: true,
	})
	if err != nil {
		rep = &verifycore.ArchiveVerifyReport{Verdict: "red", Reason: err.Error(), TruthNote: receipt.TruthNote}
	}
	out.ArchiveVerifyReport = rep
	out.ElapsedMs = time.Since(t0).Milliseconds()
	b, mErr := json.Marshal(out)
	if mErr != nil {
		return `{"ok":false,"verdict":"red","reason":"internal encode error"}`
	}
	return string(b)
}

func verifyArchiveBase64(b64 string) string {
	t0 := time.Now()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		out := archiveVerifyResult{
			Mode:                "structural",
			HeadersNote:         archiveHeadersNote,
			Build:               buildName(),
			ArchiveVerifyReport: &verifycore.ArchiveVerifyReport{Verdict: "red", Reason: "invalid base64 archive payload"},
			ElapsedMs:           time.Since(t0).Milliseconds(),
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	return verifyArchiveBytes(raw)
}

func verifyLawBookBytes(raw []byte, queryAtom, expectedPub string) string {
	t0 := time.Now()
	if strings.TrimSpace(queryAtom) != "" {
		rep, err := verifycore.ReplayQueryAgainstLawBookZip(raw, queryAtom, expectedPub)
		if err != nil {
			b, _ := json.Marshal(map[string]any{
				"ok": false, "verdict": "ERROR", "reason": err.Error(), "build": buildName(),
				"elapsedMs": time.Since(t0).Milliseconds(),
			})
			return string(b)
		}
		b, _ := json.Marshal(map[string]any{
			"ok": rep.OK, "verdict": rep.Verdict, "entailed": rep.Entailed, "queryAtom": rep.QueryAtom,
			"derivationDigest": rep.DerivationDigest, "proof": rep.Proof, "manifest": rep.Manifest,
			"truthNote": receipt.TruthNote, "build": buildName(), "elapsedMs": time.Since(t0).Milliseconds(),
		})
		return string(b)
	}
	ver, err := verifycore.VerifyLawBookZip(raw, expectedPub)
	if err != nil {
		b, _ := json.Marshal(map[string]any{
			"ok": false, "reason": err.Error(), "truthNote": receipt.TruthNote, "build": buildName(),
			"elapsedMs": time.Since(t0).Milliseconds(),
		})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{
		"ok": ver.OK, "signatureVerified": ver.SignatureVerified, "handleVerified": ver.HandleVerified,
		"manifest": ver.Manifest,
		"factsByTier": ver.FactsByTier, "rulesByTier": ver.RulesByTier, "policyRules": ver.PolicyRules,
		"truthNote": receipt.TruthNote, "build": buildName(), "elapsedMs": time.Since(t0).Milliseconds(),
	})
	return string(b)
}

func verifyLawBookBase64(b64, queryAtom, expectedPub string) string {
	t0 := time.Now()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		b, _ := json.Marshal(map[string]any{
			"ok": false, "reason": "invalid base64 Law Book zip", "build": buildName(),
			"elapsedMs": time.Since(t0).Milliseconds(),
		})
		return string(b)
	}
	return verifyLawBookBytes(raw, queryAtom, expectedPub)
}

func verifyAutoZipBytes(raw []byte, queryAtom, expectedPub string) string {
	if verifycore.IsLawBookZip(raw) {
		return verifyLawBookBytes(raw, queryAtom, expectedPub)
	}
	return verifyArchiveBytes(raw)
}

func verifyInstanceDAGJSON(text string) string {
	t0 := time.Now()
	var bundle verifycore.InstanceDAGBundle
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &bundle); err != nil {
		b, _ := json.Marshal(map[string]any{
			"ok": false, "reason": "not a valid InstanceDAG JSON bundle", "parseError": err.Error(),
			"build": buildName(), "elapsedMs": time.Since(t0).Milliseconds(),
		})
		return string(b)
	}
	var err error
	if strings.TrimSpace(bundle.IssuerSig) != "" {
		err = verifycore.VerifyInstanceDAGSigned(&bundle)
	} else {
		err = verifycore.VerifyInstanceDAG(&bundle)
	}
	if err != nil {
		b, _ := json.Marshal(map[string]any{
			"ok": false, "reason": err.Error(), "build": buildName(),
			"elapsedMs": time.Since(t0).Milliseconds(),
		})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{
		"ok": true, "shard": bundle.Shard, "verticesVerified": len(bundle.Vertices),
		"edgesVerified": len(bundle.Edges), "headMmrRoot": bundle.HeadMMRRoot,
		"build": buildName(), "elapsedMs": time.Since(t0).Milliseconds(),
	})
	return string(b)
}

func main() {
	js.Global().Set("nektarVerifyReceipt", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeString {
			return `{"ok":false,"verdict":"red","reason":"expected receipt JSON string"}`
		}
		return verifyReceipt(args[0].String())
	}))
	js.Global().Set("nektarVerifyArchive", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeString {
			return `{"ok":false,"verdict":"red","reason":"expected base64 .zip archive string"}`
		}
		return verifyArchiveBase64(args[0].String())
	}))
	js.Global().Set("nektarVerifyLawBook", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeString {
			return `{"ok":false,"reason":"expected base64 .zip Law Book string"}`
		}
		q, pub := "", ""
		if len(args) > 1 && args[1].Type() == js.TypeString {
			q = args[1].String()
		}
		if len(args) > 2 && args[2].Type() == js.TypeString {
			pub = args[2].String()
		}
		return verifyLawBookBase64(args[0].String(), q, pub)
	}))
	js.Global().Set("nektarVerifyZipBytes", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeObject {
			return `{"ok":false,"reason":"expected Uint8Array .zip bytes"}`
		}
		byteLen := args[0].Get("byteLength").Int()
		if byteLen <= 0 || byteLen > 32<<20 {
			return `{"ok":false,"reason":"invalid or oversized .zip byteLength"}`
		}
		raw := make([]byte, byteLen)
		js.CopyBytesToGo(raw, args[0])
		q, pub := "", ""
		if len(args) > 1 && args[1].Type() == js.TypeString {
			q = args[1].String()
		}
		if len(args) > 2 && args[2].Type() == js.TypeString {
			pub = args[2].String()
		}
		return verifyAutoZipBytes(raw, q, pub)
	}))
	js.Global().Set("nektarVerifyInstanceDAG", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Type() != js.TypeString {
			return `{"ok":false,"reason":"expected InstanceDAG JSON string"}`
		}
		return verifyInstanceDAGJSON(args[0].String())
	}))
	js.Global().Set("nektarVerifierInfo", js.FuncOf(func(js.Value, []js.Value) any {
		b, _ := json.Marshal(map[string]string{"version": buildinfo.CleanVersion(), "mode": "structural", "build": buildName()})
		return string(b)
	}))
	select {}
}

func buildName() string {
	return "canonical-mangle"
}
