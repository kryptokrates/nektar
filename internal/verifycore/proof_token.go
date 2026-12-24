package verifycore

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/kryptokrates/nektar-core/contracts"

	"github.com/kryptokrates/nektar-core/protocol"
)

const (
	// ProofHeaderTokenPrefix marks a self-contained, stdlib-flate-compressed, HTTP-header-safe
	// offline-verifiable AuditBundle token (`nektarp1.<base64url(flate(wireJSON))>`).
	ProofHeaderTokenPrefix = "nektarp1."
	// MaxProofHeaderTokenBytes enforces the 8 KiB single-header ceiling for Nginx/Cloudflare/Envoy compatibility.
	MaxProofHeaderTokenBytes = 8192
	// MaxProofTokenDecompressedBytes caps flate decompression at 2 MiB against zip-bomb attacks.
	MaxProofTokenDecompressedBytes = 2 << 20
)

// ErrProofTokenTooLarge is returned by EncodeProofHeaderToken when the compressed `nektarp1.*`
// header token exceeds MaxProofHeaderTokenBytes (8 KiB). Callers should surface this explicitly
// (e.g. via AdjudicateResult.ProofTokenError) instead of silently emitting an empty token.
var (
	ErrProofTokenTooLarge = errors.New("verifycore: proof header token exceeds 8 KiB limit")
	ErrUntrustedJudge     = errors.New("verifycore: untrusted Judge issuer")
	ErrVerdictNotProven   = errors.New("verifycore: adjudication verdict is not strict PROVEN")
)

// proofTokenWireV2 wraps a compact AuditBundle with a deduplicated BEEF pool so multi-citation
// anchored bundles (where Citations, ChainTail, RevocationProofs, and AdjudicationAnchorBEEF
// repeat identical NektarAnchor BEEF transactions) encode each BEEF only once inside the 8 KiB
// single-header ceiling while restoring the exact byte-for-byte AuditBundle before verification.
type proofTokenWireV2 struct {
	WireVersion int            `json:"w"`
	Bundle      *AuditBundle   `json:"b"`
	BeefPool    [][]byte       `json:"p,omitempty"`
	BeefRefs    map[string]int `json:"r,omitempty"`
}

// CompactAuditBundleForHeader strips historical AdjudicationChain entries and human-display fields
// (CompiledOutput, CausalityTrail, ProvenAssertions) not required for offline machine-to-machine
// gateway verification, then recomputes BundleHash so the resulting self-contained AuditBundle
// remains compact while preserving all cryptographic proofs (Mangle derivations, PolicyDAG, ABox
// inclusion/non-membership, Revocation SMT, SPV BEEF, and AdjudicationTransition signature).
func CompactAuditBundleForHeader(b *AuditBundle) (*AuditBundle, error) {
	if b == nil {
		return nil, errors.New("verifycore: nil AuditBundle")
	}
	cp := *b
	cp.AdjudicationChain = nil
	cp.CompiledOutput = nil
	cp.CausalityTrail = nil
	cp.ProvenAssertions = nil
	bh, err := computeAuditBundleHash(cp)
	if err != nil {
		return nil, err
	}
	cp.BundleHash = bh
	return &cp, nil
}

type beefPoolBuilder struct {
	pool  [][]byte
	index map[string]int
	refs  map[string]int
}

func newBeefPoolBuilder() *beefPoolBuilder {
	return &beefPoolBuilder{
		index: make(map[string]int),
		refs:  make(map[string]int),
	}
}

func (p *beefPoolBuilder) intern(slot string, beef []byte) {
	if len(beef) == 0 {
		return
	}
	sum := sha256.Sum256(beef)
	key := hex.EncodeToString(sum[:])
	idx, ok := p.index[key]
	if !ok {
		idx = len(p.pool)
		p.pool = append(p.pool, append([]byte(nil), beef...))
		p.index[key] = idx
	}
	p.refs[slot] = idx
}

func cloneProofBundleWithoutBEEF(pb *contracts.ProofBundle, prefix string, pool *beefPoolBuilder) *contracts.ProofBundle {
	if pb == nil {
		return nil
	}
	cp := *pb
	if len(cp.AnchorBEEF) > 0 {
		pool.intern(prefix, cp.AnchorBEEF)
		cp.AnchorBEEF = nil
	}
	if len(cp.ChainTail) > 0 {
		tail := make([]contracts.AnchorLink, len(cp.ChainTail))
		for i, ent := range cp.ChainTail {
			if len(ent.AnchorBEEF) > 0 {
				pool.intern(prefix+":t:"+strconv.Itoa(i), ent.AnchorBEEF)
				ent.AnchorBEEF = nil
			}
			tail[i] = ent
		}
		cp.ChainTail = tail
	}
	return &cp
}

func cloneEvidenceMapWithoutBEEF(src map[string]AuditFragmentEvidence, prefix string, pool *beefPoolBuilder) map[string]AuditFragmentEvidence {
	if len(src) == 0 {
		return src
	}
	dst := make(map[string]AuditFragmentEvidence, len(src))
	for k, ev := range src {
		if ev.Proof != nil {
			ev.Proof = cloneProofBundleWithoutBEEF(ev.Proof, prefix+":"+k, pool)
		}
		dst[k] = ev
	}
	return dst
}

func extractBeefPoolForWire(b *AuditBundle) *proofTokenWireV2 {
	pool := newBeefPoolBuilder()
	cp := *b
	if len(cp.AdjudicationAnchorBEEF) > 0 {
		pool.intern("adj", cp.AdjudicationAnchorBEEF)
		cp.AdjudicationAnchorBEEF = nil
	}
	if cp.ReceiptProof != nil {
		cp.ReceiptProof = cloneProofBundleWithoutBEEF(cp.ReceiptProof, "rcpt", pool)
	}
	cp.Citations = cloneEvidenceMapWithoutBEEF(cp.Citations, "cit", pool)
	cp.PremiseAncestors = cloneEvidenceMapWithoutBEEF(cp.PremiseAncestors, "anc", pool)
	cp.Rules = cloneEvidenceMapWithoutBEEF(cp.Rules, "rul", pool)
	if cp.PolicyFragment != nil && cp.PolicyFragment.Proof != nil {
		pf := *cp.PolicyFragment
		pf.Proof = cloneProofBundleWithoutBEEF(pf.Proof, "pol", pool)
		cp.PolicyFragment = &pf
	}
	if len(cp.RevocationProofs) > 0 {
		revs := make([]AuditRevocationProof, len(cp.RevocationProofs))
		for i, rv := range cp.RevocationProofs {
			if len(rv.AnchorBEEF) > 0 {
				pool.intern("rev:"+strconv.Itoa(i), rv.AnchorBEEF)
				rv.AnchorBEEF = nil
			}
			revs[i] = rv
		}
		cp.RevocationProofs = revs
	}
	wire := &proofTokenWireV2{
		WireVersion: 2,
		Bundle:      &cp,
		BeefPool:    pool.pool,
	}
	if len(pool.refs) > 0 {
		wire.BeefRefs = pool.refs
	}
	return wire
}

func restoreProofBundleBEEF(pb *contracts.ProofBundle, prefix string, pool [][]byte, refs map[string]int) error {
	if pb == nil {
		return nil
	}
	if idx, ok := refs[prefix]; ok {
		if idx < 0 || idx >= len(pool) {
			return fmt.Errorf("verifycore: invalid BEEF pool ref %d for %s", idx, prefix)
		}
		pb.AnchorBEEF = append([]byte(nil), pool[idx]...)
	}
	for i := range pb.ChainTail {
		key := prefix + ":t:" + strconv.Itoa(i)
		if idx, ok := refs[key]; ok {
			if idx < 0 || idx >= len(pool) {
				return fmt.Errorf("verifycore: invalid BEEF pool ref %d for %s", idx, key)
			}
			pb.ChainTail[i].AnchorBEEF = append([]byte(nil), pool[idx]...)
		}
	}
	return nil
}

func restoreEvidenceMapBEEF(m map[string]AuditFragmentEvidence, prefix string, pool [][]byte, refs map[string]int) error {
	for k, ev := range m {
		if ev.Proof != nil {
			if err := restoreProofBundleBEEF(ev.Proof, prefix+":"+k, pool, refs); err != nil {
				return err
			}
			m[k] = ev
		}
	}
	return nil
}

func restoreBeefPoolFromWire(w *proofTokenWireV2) (*AuditBundle, error) {
	if w == nil || w.Bundle == nil {
		return nil, errors.New("verifycore: proof token wire envelope missing bundle")
	}
	b := w.Bundle
	if idx, ok := w.BeefRefs["adj"]; ok {
		if idx < 0 || idx >= len(w.BeefPool) {
			return nil, fmt.Errorf("verifycore: invalid BEEF pool ref %d for adj", idx)
		}
		b.AdjudicationAnchorBEEF = append([]byte(nil), w.BeefPool[idx]...)
	}
	if err := restoreProofBundleBEEF(b.ReceiptProof, "rcpt", w.BeefPool, w.BeefRefs); err != nil {
		return nil, err
	}
	if err := restoreEvidenceMapBEEF(b.Citations, "cit", w.BeefPool, w.BeefRefs); err != nil {
		return nil, err
	}
	if err := restoreEvidenceMapBEEF(b.PremiseAncestors, "anc", w.BeefPool, w.BeefRefs); err != nil {
		return nil, err
	}
	if err := restoreEvidenceMapBEEF(b.Rules, "rul", w.BeefPool, w.BeefRefs); err != nil {
		return nil, err
	}
	if b.PolicyFragment != nil {
		if err := restoreProofBundleBEEF(b.PolicyFragment.Proof, "pol", w.BeefPool, w.BeefRefs); err != nil {
			return nil, err
		}
	}
	for i := range b.RevocationProofs {
		key := "rev:" + strconv.Itoa(i)
		if idx, ok := w.BeefRefs[key]; ok {
			if idx < 0 || idx >= len(w.BeefPool) {
				return nil, fmt.Errorf("verifycore: invalid BEEF pool ref %d for %s", idx, key)
			}
			b.RevocationProofs[i].AnchorBEEF = append([]byte(nil), w.BeefPool[idx]...)
		}
	}
	return b, nil
}

var (
	flateBestWriterPool = sync.Pool{
		New: func() any {
			zw, _ := flate.NewWriter(io.Discard, flate.BestCompression)
			return zw
		},
	}
	flateReaderPool sync.Pool
)

// EncodeProofHeaderToken encodes a standalone AuditBundle into a self-contained `nektarp1.*`
// HTTP header token using Go stdlib `compress/flate` + BEEF deduplication, enforcing the default
// 8 KiB Nginx/Cloudflare single-header ceiling (`MaxProofHeaderTokenBytes`).
func EncodeProofHeaderToken(b *AuditBundle) (string, error) {
	return EncodeProofHeaderTokenWithLimit(b, MaxProofHeaderTokenBytes)
}

// EncodeProofHeaderTokenWithLimit encodes a standalone AuditBundle into a `nektarp1.*` header token
// bounded by `maxBytes` (<=0 defaults to MaxProofHeaderTokenBytes). Use a larger ceiling (e.g. 16-32 KiB)
// only on gateways configured to accept full BSV SPV-anchored `NektarAnchor` BEEF headers.
func EncodeProofHeaderTokenWithLimit(b *AuditBundle, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		maxBytes = MaxProofHeaderTokenBytes
	}
	compact, err := CompactAuditBundleForHeader(b)
	if err != nil {
		return "", err
	}
	var payload any = compact
	wire := extractBeefPoolForWire(compact)
	if len(wire.BeefPool) > 0 {
		payload = wire
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("verifycore: marshal compact AuditBundle: %w", err)
	}
	var buf bytes.Buffer
	buf.Grow(min(len(raw), maxBytes))
	zw := flateBestWriterPool.Get().(*flate.Writer)
	zw.Reset(&buf)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		flateBestWriterPool.Put(zw)
		return "", err
	}
	if err := zw.Close(); err != nil {
		flateBestWriterPool.Put(zw)
		return "", err
	}
	flateBestWriterPool.Put(zw)
	tok := ProofHeaderTokenPrefix + base64.RawURLEncoding.EncodeToString(buf.Bytes())
	if len(tok) > maxBytes {
		return "", fmt.Errorf("%w (%d > %d bytes)", ErrProofTokenTooLarge, len(tok), maxBytes)
	}
	return tok, nil
}

// DecodeProofHeaderToken decodes a `nektarp1.<base64url(flate(json))>` token, a raw base64url JSON
// AuditBundle, or an inline JSON AuditBundle while enforcing bounded decompression.
func DecodeProofHeaderToken(token string) (*AuditBundle, error) {
	clean := strings.TrimSpace(token)
	if clean == "" {
		return nil, errors.New("verifycore: empty proof token")
	}
	rawJSON, err := decodeProofTokenRawJSON(clean)
	if err != nil {
		return nil, err
	}
	// Support both deduplicated wire v2 envelopes (`{"w":2,"b":{...},"p":[...]}`) and direct AuditBundle JSON
	// without double-unmarshaling the entire payload.
	if bytes.Contains(rawJSON, []byte(`"w":`)) || bytes.Contains(rawJSON, []byte(`"w" :`)) {
		var w proofTokenWireV2
		if err := json.Unmarshal(rawJSON, &w); err == nil && w.WireVersion == 2 && w.Bundle != nil {
			return restoreBeefPoolFromWire(&w)
		}
	}
	var b AuditBundle
	if err := json.Unmarshal(rawJSON, &b); err != nil {
		return nil, fmt.Errorf("verifycore: decode AuditBundle JSON: %w", err)
	}
	return &b, nil
}

func decodeProofTokenRawJSON(clean string) ([]byte, error) {
	switch {
	case strings.HasPrefix(clean, ProofHeaderTokenPrefix):
		if len(clean) > MaxProofHeaderTokenBytes*4 {
			return nil, fmt.Errorf("verifycore: proof token length %d exceeds safe header bound", len(clean))
		}
		compressed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(clean, ProofHeaderTokenPrefix))
		if err != nil {
			return nil, fmt.Errorf("verifycore: invalid base64url in nektarp1 token: %w", err)
		}
		var zr io.ReadCloser
		if pooled := flateReaderPool.Get(); pooled != nil {
			rc := pooled.(io.ReadCloser)
			if err := rc.(flate.Resetter).Reset(bytes.NewReader(compressed), nil); err == nil {
				zr = rc
			}
		}
		if zr == nil {
			zr = flate.NewReader(bytes.NewReader(compressed))
		}
		out, err := io.ReadAll(io.LimitReader(zr, MaxProofTokenDecompressedBytes+1))
		_ = zr.Close()
		flateReaderPool.Put(zr)
		if err != nil {
			return nil, fmt.Errorf("verifycore: inflate nektarp1 token: %w", err)
		}
		if len(out) > MaxProofTokenDecompressedBytes {
			return nil, fmt.Errorf("verifycore: decompressed proof token exceeds %d-byte cap", MaxProofTokenDecompressedBytes)
		}
		return out, nil
	case strings.HasPrefix(clean, "{"):
		if len(clean) > MaxProofTokenDecompressedBytes {
			return nil, fmt.Errorf("verifycore: inline JSON proof exceeds %d-byte cap", MaxProofTokenDecompressedBytes)
		}
		return []byte(clean), nil
	default:
		decoded, err := base64.RawURLEncoding.DecodeString(clean)
		if err != nil {
			return nil, fmt.Errorf("verifycore: unsupported proof token format (expected %s* or base64url AuditBundle)", ProofHeaderTokenPrefix)
		}
		if len(decoded) > MaxProofTokenDecompressedBytes {
			return nil, fmt.Errorf("verifycore: decoded proof exceeds %d-byte cap", MaxProofTokenDecompressedBytes)
		}
		return decoded, nil
	}
}

// VerifyProofHeaderToken decodes and runs full offline `VerifyAuditBundle` verification on a
// `nektarp1.*` token, enforcing pinned Judge public key, `PROVEN` verdict, and non-redacted replay.
func VerifyProofHeaderToken(
	ctx context.Context,
	token string,
	expectedIssuerPubHex string,
	opts AuditVerifyOptions,
) (*AuditBundle, *AuditBundleVerification, error) {
	bundle, err := DecodeProofHeaderToken(token)
	if err != nil {
		return nil, nil, err
	}
	ver, err := VerifyBundleForStrictGate(ctx, bundle, expectedIssuerPubHex, opts)
	return bundle, ver, err
}

// VerifyBundleForStrictGate verifies an already-decoded AuditBundle for strict PROVEN proof-gate
// admission: pinned Judge issuer public key (when non-empty), full offline AuditBundle verification,
// strict PROVEN verdict, and non-redacted/non-attestation-only replay.
func VerifyBundleForStrictGate(
	ctx context.Context,
	bundle *AuditBundle,
	expectedIssuerPubHex string,
	opts AuditVerifyOptions,
) (*AuditBundleVerification, error) {
	if bundle == nil {
		return nil, errors.New("verifycore: nil AuditBundle")
	}
	if wantPub := strings.ToLower(strings.TrimSpace(expectedIssuerPubHex)); wantPub != "" {
		if !strings.EqualFold(strings.TrimSpace(bundle.Receipt.IssuerPub), wantPub) {
			return nil, fmt.Errorf("%w: proof signed by %q, expected pinned Judge %q", ErrUntrustedJudge, bundle.Receipt.IssuerPub, expectedIssuerPubHex)
		}
	}
	ver, err := VerifyAuditBundle(ctx, bundle, opts)
	if err != nil {
		return ver, fmt.Errorf("verifycore: offline AuditBundle verification error: %w", err)
	}
	if ver == nil || !ver.OK {
		reason := "offline AuditBundle verification failed"
		if ver != nil && ver.Reason != "" {
			reason = ver.Reason
		}
		return ver, fmt.Errorf("verifycore: %s", reason)
	}
	if bundle.Adjudication == nil || bundle.Adjudication.Verdict != protocol.VerdictProven {
		got := "NONE"
		if bundle.Adjudication != nil {
			got = string(bundle.Adjudication.Verdict)
		}
		return ver, fmt.Errorf("%w: adjudication verdict is %s (require PROVEN)", ErrVerdictNotProven, got)
	}
	if bundle.PartiallyRedacted || bundle.AttestationOnly || ver.PartiallyRedacted || ver.DerivationsVerified == 0 {
		return ver, fmt.Errorf("%w: partially redacted or attestation-only bundle rejected by strict PROVEN gate", ErrVerdictNotProven)
	}
	if ver.AttestationOnly {
		// Compact HTTP header tokens (`CompactAuditBundleForHeader`) strip AdjudicationChain to stay
		// within the 8 KiB ceiling. Allow that attestation-only marker solely when the caller did not
		// request RequireStateReachability and no other redaction/attestation cause is present.
		onlyMissingStateChain := !opts.RequireStateReachability &&
			!ver.StateReachabilityVerified &&
			bundle.Adjudication != nil && !bundle.Adjudication.Detached && bundle.Adjudication.Seq > 1 &&
			len(bundle.AdjudicationChain) == 0 &&
			ver.HonestyNote == StateReachabilityAttestationHonestyNote
		if !onlyMissingStateChain {
			return ver, fmt.Errorf("%w: partially redacted or attestation-only bundle rejected by strict PROVEN gate", ErrVerdictNotProven)
		}
	}
	return ver, nil
}
