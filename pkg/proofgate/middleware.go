package proofgate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	// DefaultHeaderName is the canonical HTTP request header carrying a self-contained `nektarp1.*` proof.
	DefaultHeaderName = "X-Nektar-Proof"
	// DefaultMaxAge bounds proof freshness against the Judge-signed AdjudicationTransition.TimestampMS.
	DefaultMaxAge = 60 * time.Second
	// DefaultMaxClockSkew bounds allowed forward clock drift on Transition.TimestampMS.
	DefaultMaxClockSkew = 10 * time.Second
	// DefaultMaxBodyBytes bounds request body hashing (1 MiB).
	DefaultMaxBodyBytes = int64(1 << 20)
)

// Config configures RequireProven HTTP middleware and NewReverseProxy.
type Config struct {
	// ExpectedIssuerPubHex is the pinned 66-hex compressed secp256k1 public key of the trusted Robot Judge (required).
	ExpectedIssuerPubHex string
	// ExpectedShard optionally pins the Law Book shard name (e.g., "finance").
	ExpectedShard string
	// ExpectedPredicate optionally pins the exact head predicate of QueryAtom (e.g., "allow_http_request" or "can_spend").
	ExpectedPredicate string
	// HeaderName overrides DefaultHeaderName ("X-Nektar-Proof").
	HeaderName string
	// MaxAge bounds how old the Judge-signed Transition.TimestampMS may be (default: 60s).
	MaxAge time.Duration
	// MaxClockSkew bounds how far in the future Transition.TimestampMS may be (default: 10s).
	MaxClockSkew time.Duration
	// MaxBodyBytes bounds HTTP body reading for hashing/restoration (default: 1 MiB).
	MaxBodyBytes int64
	// MaxHeaderBytes overrides the default 8 KiB (`verifycore.MaxProofHeaderTokenBytes`) ceiling
	// for `nektarp1.*` headers (e.g. set to 16384 or 32768 when RequireAnchored is true).
	MaxHeaderBytes int
	// RequireAnchored rejects unanchored draft proofs when true (default: false for sub-second L2 checks).
	RequireAnchored bool
	// DisableRequestBinding disables mandatory HTTP (req_method, req_uri, req_path, req_query, req_body_sha256)
	// ContextAttrs verification. Keep false (default) to prevent request/query-string substitution attacks.
	DisableRequestBinding bool
	// ExtractExpectedQuery computes the exact (expectedShard, expectedQueryAtom) for a live HTTP request.
	ExtractExpectedQuery func(r *http.Request, body []byte) (shard, queryAtom string, err error)
	// ResolveReceiptToken optionally resolves a bare 32-byte `nektarr1.*` hash pointer into an AuditBundle
	// on same-host deployments; zero-network offline `nektarp1.*` verification is always preferred.
	ResolveReceiptToken func(ctx context.Context, nektarr1 string) (*verifycore.AuditBundle, error)
	// ReplayGuard tracks consumed single-use proof IDs (default: NewMemoryReplayTracker(10_000, 10m)).
	ReplayGuard ReplayTracker
	// Now overrides time.Now for deterministic tests.
	Now func() time.Time
}

// VerifiedProof is attached to the downstream request context after all offline checks pass.
type VerifiedProof struct {
	IssuerPubHex     string
	ActorPubHex      string
	Shard            string
	QueryAtom        string
	Predicate        string
	ClearanceRoot    string
	TransitionID     string
	DerivationDigest string
	BundleHash       string
	TimestampMS      int64
	Bundle           *verifycore.AuditBundle
}

type verifiedProofCtxKey struct{}

// VerifiedFromContext extracts the middleware-verified Nektar proof from a downstream handler's context.
func VerifiedFromContext(ctx context.Context) (*VerifiedProof, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(verifiedProofCtxKey{}).(*VerifiedProof)
	return v, ok && v != nil
}

// ComputeRequestContextAttrs produces the canonical HTTP request binding attributes committed into
// AdjudicationTransition.InputDigest (sigma_i), binding method, full RequestURI (path + raw query),
// path, raw query, and SHA-256 of body bytes.
func ComputeRequestContextAttrs(r *http.Request, body []byte) map[string]string {
	sum := sha256.Sum256(body)
	method := http.MethodGet
	reqURI := "/"
	reqPath := "/"
	rawQuery := ""
	if r != nil {
		if strings.TrimSpace(r.Method) != "" {
			method = strings.ToUpper(strings.TrimSpace(r.Method))
		}
		if r.URL != nil {
			reqURI = r.URL.RequestURI()
			reqPath = r.URL.Path
			if reqPath == "" {
				reqPath = "/"
			}
			rawQuery = r.URL.RawQuery
		}
	}
	return map[string]string{
		"req_method":      method,
		"req_uri":         reqURI,
		"req_path":        reqPath,
		"req_query":       rawQuery,
		"req_body_sha256": hex.EncodeToString(sum[:]),
	}
}

func writeGateErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": msg,
		"code":  code,
	})
}

type gatePolicy struct {
	cfg         Config
	hdrName     string
	maxAge      time.Duration
	maxSkew     time.Duration
	maxBody     int64
	maxHdrBytes int
	replay      ReplayTracker
	nowFn       func() time.Time
	pinnedJudge string
	pinnedShard string
	pinnedPred  string
}

func compileGatePolicy(cfg Config) gatePolicy {
	hdrName := strings.TrimSpace(cfg.HeaderName)
	if hdrName == "" {
		hdrName = DefaultHeaderName
	}
	maxAge := cfg.MaxAge
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	maxSkew := cfg.MaxClockSkew
	if maxSkew <= 0 {
		maxSkew = DefaultMaxClockSkew
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	maxHdr := cfg.MaxHeaderBytes
	if maxHdr <= 0 {
		maxHdr = verifycore.MaxProofHeaderTokenBytes
	}
	replay := cfg.ReplayGuard
	if replay == nil {
		replay = NewMemoryReplayTracker(10_000, max(10*time.Minute, maxAge*2))
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return gatePolicy{
		cfg:         cfg,
		hdrName:     hdrName,
		maxAge:      maxAge,
		maxSkew:     maxSkew,
		maxBody:     maxBody,
		maxHdrBytes: maxHdr,
		replay:      replay,
		nowFn:       nowFn,
		pinnedJudge: strings.ToLower(strings.TrimSpace(cfg.ExpectedIssuerPubHex)),
		pinnedShard: strings.TrimSpace(cfg.ExpectedShard),
		pinnedPred:  strings.TrimSpace(cfg.ExpectedPredicate),
	}
}

func (p gatePolicy) evaluate(r *http.Request, rawHeader string, bodyBytes []byte) (*VerifiedProof, int, string, string) {
	bundle, status, code, errMsg := verifyIncomingProofHeader(r.Context(), rawHeader, p.pinnedJudge, p.cfg)
	if code != "" {
		return nil, status, code, errMsg
	}
	adj := bundle.Adjudication
	now := p.nowFn()
	if fCode, fMsg := checkSignedFreshness(adj.TimestampMS, now, p.maxAge, p.maxSkew); fCode != "" {
		return nil, http.StatusForbidden, fCode, fMsg
	}
	if p.pinnedShard != "" && adj.Shard != p.pinnedShard {
		return nil, http.StatusForbidden, "ERR_SHARD_MISMATCH",
			fmt.Sprintf("proof shard %q does not match expected shard %q", adj.Shard, p.pinnedShard)
	}
	headPred, okAtom := extractAtomPredicate(adj.QueryAtom)
	if !okAtom {
		return nil, http.StatusForbidden, "ERR_PROOF_INVALID", "proof queryAtom is not a valid ground Mangle atom"
	}
	if p.pinnedPred != "" && headPred != p.pinnedPred {
		return nil, http.StatusForbidden, "ERR_PREDICATE_MISMATCH",
			fmt.Sprintf("proof predicate %q does not match required predicate %q", headPred, p.pinnedPred)
	}
	if st, c, m := p.checkQueryAndRequestBinding(r, bodyBytes, bundle); c != "" {
		return nil, st, c, m
	}
	replayKey := adj.ID + ":" + bundle.BundleHash
	if !p.replay.Claim(replayKey, now) {
		return nil, http.StatusConflict, "ERR_PROOF_REPLAYED", "proof token has already been consumed"
	}
	return &VerifiedProof{
		IssuerPubHex:     strings.ToLower(strings.TrimSpace(bundle.Receipt.IssuerPub)),
		ActorPubHex:      strings.ToLower(strings.TrimSpace(adj.ActorPubHex)),
		Shard:            adj.Shard,
		QueryAtom:        adj.QueryAtom,
		Predicate:        headPred,
		ClearanceRoot:    adj.ClearanceRoot,
		TransitionID:     adj.ID,
		DerivationDigest: adj.DerivationDigest,
		BundleHash:       bundle.BundleHash,
		TimestampMS:      adj.TimestampMS,
		Bundle:           bundle,
	}, 0, "", ""
}

func (p gatePolicy) checkQueryAndRequestBinding(r *http.Request, bodyBytes []byte, bundle *verifycore.AuditBundle) (int, string, string) {
	adj := bundle.Adjudication
	if p.cfg.ExtractExpectedQuery != nil {
		wantShard, wantQuery, err := p.cfg.ExtractExpectedQuery(r, bodyBytes)
		if err != nil {
			return http.StatusBadRequest, "ERR_QUERY_EXTRACT_FAILED", err.Error()
		}
		if strings.TrimSpace(wantShard) != "" && adj.Shard != strings.TrimSpace(wantShard) {
			return http.StatusForbidden, "ERR_SHARD_MISMATCH",
				fmt.Sprintf("proof shard %q mismatches route shard %q", adj.Shard, wantShard)
		}
		if normWant, okW := normalizeGroundAtom(wantQuery); !okW || adj.QueryAtom != normWant {
			return http.StatusForbidden, "ERR_QUERY_MISMATCH",
				fmt.Sprintf("proof queryAtom %q does not authorize request query %q", adj.QueryAtom, wantQuery)
		}
	}
	if !p.cfg.DisableRequestBinding {
		if err := checkHTTPRequestBinding(r, bodyBytes, bundle); err != nil {
			return http.StatusForbidden, "ERR_REQUEST_BINDING_MISMATCH", err.Error()
		}
	}
	return 0, "", ""
}

// RequireProven returns net/http middleware that fail-closed rejects every request unless it carries
// a fresh, single-use, offline-verified PROVEN proof signed by Config.ExpectedIssuerPubHex.
func RequireProven(cfg Config) func(http.Handler) http.Handler {
	pol := compileGatePolicy(cfg)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if pol.pinnedJudge == "" {
				writeGateErr(w, http.StatusInternalServerError, "ERR_GATE_MISCONFIGURED", "proofgate requires ExpectedIssuerPubHex")
				return
			}
			rawHeader := strings.TrimSpace(r.Header.Get(pol.hdrName))
			if rawHeader == "" {
				writeGateErr(w, http.StatusUnauthorized, "ERR_PROOF_MISSING", fmt.Sprintf("missing %s header", pol.hdrName))
				return
			}
			if len(rawHeader) > pol.maxHdrBytes && strings.HasPrefix(rawHeader, verifycore.ProofHeaderTokenPrefix) {
				writeGateErr(w, http.StatusRequestHeaderFieldsTooLarge, "ERR_PROOF_HEADER_TOO_LARGE",
					fmt.Sprintf("%s exceeds %d-byte single-header ceiling", pol.hdrName, pol.maxHdrBytes))
				return
			}
			bodyBytes, okBody := readAndRestoreRequestBody(w, r, pol.maxBody)
			if !okBody {
				return
			}
			vp, status, code, msg := pol.evaluate(r, rawHeader, bodyBytes)
			if code != "" {
				writeGateErr(w, status, code, msg)
				return
			}
			ctx := context.WithValue(r.Context(), verifiedProofCtxKey{}, vp)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// NewReverseProxy creates a standalone proof-gated reverse proxy forwarding verified requests to upstream.
// Downstream services receive verified identity headers (`X-Nektar-Verified-Actor`, `X-Nektar-Verified-Query`,
// `X-Nektar-Verified-Transition`, `X-Nektar-Verified-Clearance`) stripped of any spoofed client values first.
func NewReverseProxy(upstream *url.URL, cfg Config) http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.Header.Del("X-Nektar-Verified-Actor")
			pr.Out.Header.Del("X-Nektar-Verified-Judge")
			pr.Out.Header.Del("X-Nektar-Verified-Query")
			pr.Out.Header.Del("X-Nektar-Verified-Transition")
			pr.Out.Header.Del("X-Nektar-Verified-Clearance")
			if vp, ok := VerifiedFromContext(pr.In.Context()); ok {
				pr.Out.Header.Set("X-Nektar-Verified-Actor", vp.ActorPubHex)
				pr.Out.Header.Set("X-Nektar-Verified-Judge", vp.IssuerPubHex)
				pr.Out.Header.Set("X-Nektar-Verified-Query", vp.QueryAtom)
				pr.Out.Header.Set("X-Nektar-Verified-Transition", vp.TransitionID)
				pr.Out.Header.Set("X-Nektar-Verified-Clearance", vp.ClearanceRoot)
			}
		},
	}
	return RequireProven(cfg)(rp)
}

func readAndRestoreRequestBody(w http.ResponseWriter, r *http.Request, maxBody int64) ([]byte, bool) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeGateErr(w, http.StatusRequestEntityTooLarge, "ERR_BODY_TOO_LARGE",
				fmt.Sprintf("request body exceeds %d-byte proofgate limit", maxBody))
			return nil, false
		}
		writeGateErr(w, http.StatusBadRequest, "ERR_BODY_READ_FAILED", err.Error())
		return nil, false
	}
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	return bodyBytes, true
}

func verifyIncomingProofHeader(
	ctx context.Context,
	rawHeader, pinnedJudge string,
	cfg Config,
) (*verifycore.AuditBundle, int, string, string) {
	var bundle *verifycore.AuditBundle
	var err error
	if strings.HasPrefix(rawHeader, reasoning.ReceiptTokenPrefix) {
		if cfg.ResolveReceiptToken == nil {
			return nil, http.StatusForbidden, "ERR_PROOF_INVALID",
				"bare nektarr1.* hash requires ResolveReceiptToken; pass self-contained offline nektarp1.* proof header"
		}
		bundle, err = cfg.ResolveReceiptToken(ctx, rawHeader)
		if err != nil || bundle == nil {
			return nil, http.StatusForbidden, "ERR_PROOF_INVALID", fmt.Sprintf("resolve nektarr1 receipt: %v", err)
		}
	} else {
		bundle, err = verifycore.DecodeProofHeaderToken(rawHeader)
		if err != nil {
			return nil, http.StatusForbidden, "ERR_PROOF_INVALID", err.Error()
		}
	}

	if !strings.EqualFold(strings.TrimSpace(bundle.Receipt.IssuerPub), pinnedJudge) {
		return nil, http.StatusForbidden, "ERR_UNTRUSTED_JUDGE",
			fmt.Sprintf("proof signed by %q, expected pinned Judge %q", bundle.Receipt.IssuerPub, pinnedJudge)
	}
	ver, vErr := verifycore.VerifyAuditBundle(ctx, bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   !cfg.RequireAnchored,
	})
	if vErr != nil {
		return nil, http.StatusForbidden, "ERR_PROOF_INVALID", vErr.Error()
	}
	if ver == nil || !ver.OK {
		reason := "offline AuditBundle verification failed"
		if ver != nil && ver.Reason != "" {
			reason = ver.Reason
		}
		return nil, http.StatusForbidden, "ERR_PROOF_INVALID", reason
	}
	if bundle.Adjudication == nil || bundle.Adjudication.Verdict != core.VerdictProven {
		got := "NONE"
		if bundle.Adjudication != nil {
			got = string(bundle.Adjudication.Verdict)
		}
		return nil, http.StatusForbidden, "ERR_VERDICT_NOT_PROVEN",
			fmt.Sprintf("adjudication verdict is %s (require PROVEN)", got)
	}
	if bundle.PartiallyRedacted || ver.AttestationOnly {
		return nil, http.StatusForbidden, "ERR_VERDICT_NOT_PROVEN",
			"partially redacted or attestation-only bundle rejected by strict PROVEN gate"
	}
	return bundle, 0, "", ""
}

func checkSignedFreshness(tsMS int64, now time.Time, maxAge, maxSkew time.Duration) (string, string) {
	if tsMS <= 0 {
		return "ERR_STALE_PROOF", "signed AdjudicationTransition missing timestampMs"
	}
	proofTime := time.UnixMilli(tsMS)
	if now.Sub(proofTime) > maxAge {
		return "ERR_STALE_PROOF", fmt.Sprintf("proof expired (age %s > maxAge %s)", now.Sub(proofTime).Round(time.Millisecond), maxAge)
	}
	if proofTime.Sub(now) > maxSkew {
		return "ERR_STALE_PROOF", fmt.Sprintf("proof timestamp is too far in the future (+%s > +%s)", proofTime.Sub(now).Round(time.Millisecond), maxSkew)
	}
	return "", ""
}

func checkHTTPRequestBinding(r *http.Request, body []byte, bundle *verifycore.AuditBundle) error {
	if bundle == nil || len(bundle.ContextAttrs) == 0 {
		return errors.New("proof missing signed HTTP request binding contextAttrs (req_method, req_uri, req_body_sha256)")
	}
	want := ComputeRequestContextAttrs(r, body)
	for _, k := range []string{"req_method", "req_uri", "req_path", "req_query", "req_body_sha256"} {
		got, ok := bundle.ContextAttrs[k]
		if !ok || got != want[k] {
			return fmt.Errorf("signed %s=%q mismatches live HTTP request %q", k, got, want[k])
		}
	}
	return nil
}

func extractAtomPredicate(atomStr string) (string, bool) {
	a, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return "", false
	}
	return a.Predicate.Symbol, true
}

func normalizeGroundAtom(atomStr string) (string, bool) {
	a, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return "", false
	}
	return a.String(), true
}
