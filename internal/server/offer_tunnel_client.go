package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/kryptokrates/nektar-core/hub"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
)

const (
	offerTunnelMaxConcurrentWorkers = 16
	offerTunnelMaxBodyBytes         = 4 << 20
	offerTunnelInitialBackoff       = time.Second
	offerTunnelMaxBackoff           = 30 * time.Second
)

// offerTunnelAllowedInboundHeaders restricts headers accepted from a Hub tunnel frame so a
// compromised Hub can NEVER inject operator tokens, cookies, or forwarding headers.
var offerTunnelAllowedInboundHeaders = []string{
	"Content-Type",
	"Accept",
	"X-Bsv-Payment",
	"X-Nektar-Payment-Channel",
	"X-Nektar-Checkout-Token",
}

// offerTunnelAllowedOutboundHeaders restricts headers returned from Provider back through Hub.
var offerTunnelAllowedOutboundHeaders = []string{
	"Content-Type",
	"X-Bsv-Payment-Version",
	"X-Bsv-Payment-Protocol",
	"X-Bsv-Payment-Satoshis-Required",
	"X-Bsv-Payment-Derivation-Prefix",
	"X-Bsv-Payment-Payee",
	"X-Bsv-Payment-Satoshis-Paid",
	"X-Bsv-Payment-Txid",
	"X-Bsv-Payment-Idempotent-Replay",
	"X-Nektar-Meter-Voucher",
	"X-Nektar-Meter-Agreed-Units",
	"X-Nektar-Payee-Pubkey",
	"X-Nektar-Payment-Protocol",
	"X-Nektar-Checkout-Url",
	"X-Nektar-Offer-Id",
	"X-Nektar-Offer-Rules-Root",
	"X-Nektar-Batch-Count",
}

// EnsureOfferTunnel starts (or keeps alive) a single hardened outbound SSE reverse-tunnel from
// this Provider node to hubURL so NAT-bound nodes can serve pay-per-use offers without exposing
// an inbound HTTPS port. Safe to call repeatedly; idempotent per hubURL.
func (a *App) EnsureOfferTunnel(hubURL string) {
	if a == nil || a.mem == nil || a.mem.Chain() == nil {
		return
	}
	u := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if u == "" {
		return
	}
	if err := hub.ValidateOfferEndpointURL(u+"/v1/offers/tunnel/stream", a.mem.Chain().Network()); err != nil {
		log.Printf("offer-tunnel: refusing unsafe hub URL %q: %v", u, err)
		return
	}
	a.tunnelMu.Lock()
	if a.offerTunnels == nil {
		a.offerTunnels = make(map[string]context.CancelFunc)
	}
	if _, active := a.offerTunnels[u]; active {
		a.tunnelMu.Unlock()
		return
	}
	a.tunnelMu.Unlock()

	a.goBackground(func(bgCtx context.Context) {
		tCtx, cancel := context.WithCancel(bgCtx)
		a.tunnelMu.Lock()
		if _, exists := a.offerTunnels[u]; exists {
			a.tunnelMu.Unlock()
			cancel()
			return
		}
		a.offerTunnels[u] = cancel
		a.tunnelMu.Unlock()

		defer func() {
			cancel()
			a.tunnelMu.Lock()
			delete(a.offerTunnels, u)
			a.tunnelMu.Unlock()
		}()
		a.runOfferTunnelLoop(tCtx, u)
	})
}

func (a *App) offerTunnelHTTPClient(timeout time.Duration) *http.Client {
	netName := ""
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
	}
	allowLocal := netName == "memory" || netName == "regtest" || netName == "local" ||
		strings.TrimSpace(os.Getenv("NEKTAR_ALLOW_LOCAL_OFFER_TEST")) == "1"
	if allowLocal {
		return &http.Client{Timeout: timeout}
	}
	return sysutil.SafeHTTPClientForNetwork(netName, timeout)
}

func (a *App) runOfferTunnelLoop(ctx context.Context, hubURL string) {
	backoff := offerTunnelInitialBackoff
	sem := make(chan struct{}, offerTunnelMaxConcurrentWorkers)
	streamClient := a.offerTunnelHTTPClient(0) // no timeout on long-lived SSE stream
	replyClient := a.offerTunnelHTTPClient(15 * time.Second)
	parsedHub, _ := url.Parse(hubURL)
	hubHost := hubURL
	if parsedHub != nil && parsedHub.Host != "" {
		hubHost = parsedHub.Host
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		connected, err := a.runSingleOfferTunnelSession(ctx, streamClient, replyClient, hubURL, hubHost, sem)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = offerTunnelInitialBackoff
		}
		if err != nil {
			log.Printf("offer-tunnel (%s): disconnected (%v); reconnecting in %s", hubURL, err, backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, offerTunnelMaxBackoff)
	}
}

func (a *App) runSingleOfferTunnelSession(
	ctx context.Context,
	streamClient *http.Client,
	replyClient *http.Client,
	hubURL, hubHost string,
	sem chan struct{},
) (bool, error) {
	signPub, err := a.mem.Chain().SigningPubKey(ctx)
	if err != nil || signPub == nil {
		return false, fmt.Errorf("signing key unavailable: %w", err)
	}
	pubHex := strings.ToLower(hex.EncodeToString(signPub.Compressed()))
	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return false, err
	}
	nonce := hex.EncodeToString(nonceBytes[:])
	tsStr := strconv.FormatInt(time.Now().Unix(), 10)
	sigBytes, err := a.mem.Chain().SignDigest(ctx, hub.OfferTunnelStreamDigest(pubHex, tsStr, nonce))
	if err != nil || len(sigBytes) == 0 {
		return false, fmt.Errorf("sign tunnel handshake: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hubURL+"/v1/offers/tunnel/stream", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-Nektar-Tunnel-Pub", pubHex)
	req.Header.Set("X-Nektar-Tunnel-Ts", tsStr)
	req.Header.Set("X-Nektar-Tunnel-Nonce", nonce)
	req.Header.Set("X-Nektar-Tunnel-Sig", hex.EncodeToString(sigBytes))

	resp, err := streamClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	var eventName string
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if after, ok := strings.CutPrefix(line, "event: "); ok {
			eventName = strings.TrimSpace(after)
			continue
		}
		if eventName == "request" && strings.HasPrefix(line, "data: ") {
			var tReq hub.OfferTunnelRequest
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &tReq); err != nil {
				continue
			}
			// Dispatch each incoming tunneled request in a bounded worker goroutine so slow
			// ARC broadcasts or Mangle queries NEVER block SSE reads or keepalives.
			select {
			case sem <- struct{}{}:
				go func(r hub.OfferTunnelRequest) {
					defer func() { <-sem }()
					a.handleTunneledOfferRequest(ctx, replyClient, hubURL, hubHost, pubHex, r)
				}(tReq)
			case <-ctx.Done():
				return true, ctx.Err()
			default:
				// Do not spawn unbounded overflow goroutines; drop busy reply if tunnel worker pool is saturated.
				a.postSignedTunnelReply(ctx, replyClient, hubURL, pubHex, tReq.ReqID, http.StatusServiceUnavailable,
					map[string]string{"Content-Type": "application/json"},
					[]byte(`{"code":"ERR_TUNNEL_BUSY","error":"provider tunnel concurrency limit reached"}`))
			}
		}
	}
	if err := sc.Err(); err != nil {
		return true, err
	}
	return true, io.EOF
}

// dispatchTunneledOfferRequest strictly enforces the 2-route allowlist, strips all operator/cookie/
// proxy headers, marks RemoteAddr as non-loopback ("tunnel:<hubHost>"), forces unauthenticated
// external CallerAuth, and dispatches ONLY to externalAdjudicateHandler / externalAdjudicateBatchHandler
// (NEVER to a.Handler()!).
type offerTunnelMetaKey struct{}

type offerTunnelMeta struct {
	HubHost string
	OfferID string
}

func withOfferTunnelMeta(ctx context.Context, meta offerTunnelMeta) context.Context {
	return context.WithValue(ctx, offerTunnelMetaKey{}, meta)
}

func offerTunnelMetaFromContext(ctx context.Context) (offerTunnelMeta, bool) {
	if ctx == nil {
		return offerTunnelMeta{}, false
	}
	m, ok := ctx.Value(offerTunnelMetaKey{}).(offerTunnelMeta)
	return m, ok
}

func (a *App) dispatchTunneledOfferRequest(ctx context.Context, hubHost string, tReq hub.OfferTunnelRequest) (int, map[string]string, []byte) {
	if strings.TrimSpace(tReq.ReqID) == "" {
		return http.StatusBadRequest, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_MISSING_REQ_ID","error":"tunnel request missing reqId"}`)
	}
	if tReq.ExpiresAt > 0 && time.Now().UnixMilli() > tReq.ExpiresAt {
		return http.StatusGone, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_EXPIRED","error":"tunnel request expired before delivery"}`)
	}
	if !strings.EqualFold(strings.TrimSpace(tReq.Method), http.MethodPost) {
		return http.StatusMethodNotAllowed, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_METHOD_FORBIDDEN","error":"only POST is permitted over offer tunnel"}`)
	}
	var targetHandler http.Handler
	switch strings.TrimSpace(tReq.Path) {
	case "/v1/adjudicate":
		targetHandler = a.externalAdjudicateHandler
	case "/v1/adjudicate/batch":
		targetHandler = a.externalAdjudicateBatchHandler
	default:
		// Hardened Track 3 security boundary: NEVER expose /v1/vaults, /v1/wallet, /v1/clearances, etc.
		return http.StatusForbidden, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_PATH_FORBIDDEN","error":"disallowed tunnel target path"}`)
	}
	if targetHandler == nil {
		return http.StatusServiceUnavailable, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_HANDLER_UNAVAILABLE","error":"external adjudicate handler unavailable"}`)
	}

	rawBody, err := base64.StdEncoding.DecodeString(tReq.BodyBase64)
	if err != nil {
		return http.StatusBadRequest, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_BAD_BODY","error":"invalid base64 request body"}`)
	}
	if len(rawBody) > 1<<20 {
		return http.StatusRequestEntityTooLarge, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_BODY_TOO_LARGE","error":"tunneled request exceeds 1 MiB"}`)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	// Explicitly attach unauthenticated external caller identity (never operator, never loopback!)
	// plus the originating (hubHost, offerId) so multi-hub offers on the same shard keep distinct prices.
	reqCtx = WithCallerAuth(reqCtx, CallerAuth{Authenticated: false, IsOperator: false})
	reqCtx = withOfferTunnelMeta(reqCtx, offerTunnelMeta{
		HubHost: strings.TrimSpace(hubHost),
		OfferID: strings.TrimSpace(tReq.OfferID),
	})

	synReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, tReq.Path, bytes.NewReader(rawBody))
	if err != nil {
		return http.StatusBadRequest, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_REQ_BUILD","error":"failed constructing synthetic request"}`)
	}
	synReq.RemoteAddr = "tunnel:" + hubHost
	// Copy ONLY strictly allowlisted inbound headers (strips Authorization, Cookie, X-Forwarded-*, X-Nektar-Operator-*, etc.).
	for _, hName := range offerTunnelAllowedInboundHeaders {
		for k, v := range tReq.Headers {
			if strings.EqualFold(k, hName) && strings.TrimSpace(v) != "" {
				synReq.Header.Set(hName, v)
				break
			}
		}
	}
	if synReq.Header.Get("Content-Type") == "" {
		synReq.Header.Set("Content-Type", "application/json")
	}

	rec := httptest.NewRecorder()
	targetHandler.ServeHTTP(rec, synReq)

	respBody := rec.Body.Bytes()
	if len(respBody) > offerTunnelMaxBodyBytes {
		return http.StatusBadGateway, map[string]string{"Content-Type": "application/json"},
			[]byte(`{"code":"ERR_TUNNEL_RESP_TOO_LARGE","error":"provider response exceeded 4 MiB cap"}`)
	}
	outHeaders := make(map[string]string, len(offerTunnelAllowedOutboundHeaders))
	for _, hName := range offerTunnelAllowedOutboundHeaders {
		if v := strings.TrimSpace(rec.Header().Get(hName)); v != "" {
			outHeaders[hName] = v
		}
	}
	return rec.Code, outHeaders, respBody
}

func (a *App) handleTunneledOfferRequest(
	ctx context.Context,
	replyClient *http.Client,
	hubURL, hubHost, pubHex string,
	tReq hub.OfferTunnelRequest,
) {
	status, hdrs, body := a.dispatchTunneledOfferRequest(ctx, hubHost, tReq)
	a.postSignedTunnelReply(ctx, replyClient, hubURL, pubHex, tReq.ReqID, status, hdrs, body)
}

func (a *App) postSignedTunnelReply(
	ctx context.Context,
	replyClient *http.Client,
	hubURL, pubHex, reqID string,
	statusCode int,
	hdrs map[string]string,
	rawBody []byte,
) {
	if strings.TrimSpace(reqID) == "" {
		return
	}
	sigBytes, err := a.mem.Chain().SignDigest(ctx, hub.OfferTunnelReplyDigest(pubHex, reqID, statusCode, rawBody))
	if err != nil || len(sigBytes) == 0 {
		log.Printf("offer-tunnel: sign reply %s failed: %v", reqID, err)
		return
	}
	reply := hub.OfferTunnelReply{
		ReqID:          reqID,
		ProviderPubHex: pubHex,
		StatusCode:     statusCode,
		Headers:        hdrs,
		BodyBase64:     base64.StdEncoding.EncodeToString(rawBody),
		SigHex:         hex.EncodeToString(sigBytes),
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rCtx, http.MethodPost, hubURL+"/v1/offers/tunnel/reply", bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := replyClient.Do(req)
	if err != nil {
		log.Printf("offer-tunnel: post reply %s to %s failed: %v", reqID, hubURL, err)
		return
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("offer-tunnel: hub %s rejected reply %s (status=%d, bytes=%d): HTTP %d: %s",
			hubURL, reqID, statusCode, len(rawBody), resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
}
