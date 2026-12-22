package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func (a *App) handleToolCall(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	exec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		res, err := a.toolbox.Call(r.Context(), name, raw)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errToolForbidden) {
				status = http.StatusForbidden
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	a.withPaywall(name, exec).ServeHTTP(w, r)
}

func (a *App) buildPublicCardSummary() map[string]any {
	receipts, _ := a.mem.DB().ListReceipts(1000)
	return map[string]any{
		"version":         buildinfo.CleanVersion(),
		"protocolVersion": buildinfo.APIProtocolVersion,
		"identityPub":     a.mem.Chain().IdentityPubHex(),
		"network":         a.mem.Chain().Network(),
		"receiptCount":    len(receipts),
		"earnedSats":      uint64(0),
		"truthNote":       reasoning.TruthNote,
	}
}

func (a *App) handlePublicCard(w http.ResponseWriter, r *http.Request) {
	card := a.buildPublicCardSummary() //nolint:contextcheck // store.DB.ListReceipts/ListDeals have no context parameter
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusOK, card)
		return
	}
	idPub := a.mem.Chain().IdentityPubHex()
	netName := a.mem.Chain().Network()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>Nektar Agent Card</title>
<meta property="og:type" content="website">
<meta property="og:site_name" content="Nektar">
<meta property="og:title" content="Nektar — Shared Agent Brain &amp; Immune System">
<meta property="og:description" content="%v checkable receipts · Shared drift-checked memory &amp; deterministic Immune System (%v sats on BSV %s optional).">
<meta property="og:image" content="https://nektar.run/og-card.jpg?v=3">
<meta name="twitter:card" content="summary_large_image">
<meta name="twitter:site" content="@nektardotrun">
<meta name="twitter:title" content="Nektar — Shared Agent Brain &amp; Immune System">
<meta name="twitter:description" content="%v checkable receipts · Shared drift-checked memory &amp; deterministic Immune System (%v sats on BSV %s optional).">
<meta name="twitter:image" content="https://nektar.run/og-card.jpg?v=3">
<script>(function(){try{var p=localStorage.getItem('nektar.theme');var r=(p==='light'||p==='dark')?p:(window.matchMedia&&window.matchMedia('(prefers-color-scheme: light)').matches?'light':'dark');document.documentElement.dataset.theme=r;}catch(e){}})();</script>
<style>:root{color-scheme:dark;--bg:#141110;--card:#1d1a18;--line:#3a2f28;--ink:#f4efe6;--mut:#9e958a;--amber:#f59e0b}
@media (prefers-color-scheme:light){:root:not([data-theme=dark]){color-scheme:light;--bg:#faf8f5;--card:#ffffff;--line:#e5ddd3;--ink:#1c1714;--mut:#6c6258;--amber:#b45309}}
:root[data-theme=light]{color-scheme:light;--bg:#faf8f5;--card:#ffffff;--line:#e5ddd3;--ink:#1c1714;--mut:#6c6258;--amber:#b45309}
body{font-family:system-ui,sans-serif;max-width:680px;margin:2rem auto;padding:1rem;background:var(--bg);color:var(--ink)}
.card{background:var(--card);border:1px solid var(--line);border-radius:14px;padding:1.5rem;margin-bottom:1rem}
h1{color:var(--amber);margin:0 0 .4rem}.sub{color:var(--mut);margin-top:0}code{color:var(--amber);word-break:break-all}a{color:var(--amber)}
pre{background:var(--bg);border:1px solid var(--line);border-radius:8px;padding:.75rem;overflow-x:auto;font-size:.82rem}</style></head><body>
<div class="card"><h1>Nektar Shared Agent Brain &amp; Immune System</h1>
<p class="sub">One shared, drift-checked memory and deterministic Immune System for your AI agents (optional creator Live Oracles on BSV).</p>
<p><strong>Identity:</strong> <code>%s</code></p>
<p><strong>Network:</strong> %s · <a href="/.well-known/nektar">Discovery JSON ↗</a></p>
<p><strong>Checkable Receipts:</strong> %v · <strong>Earned:</strong> %v sats</p>
<p><small>%s</small></p></div>
<div class="card"><h3>Dock your AI agents in 25 seconds</h3>
<p>Give Claude Code, Cursor, Codex, Gemini, Hermes, and OpenClaw shared, poison-proof memory &amp; receipts in 1 command:</p>
<pre>curl -fsSL https://nektar.run/install.sh | sh</pre>
<p><small><a href="https://nektar.run">nektar.run ↗</a> · <a href="https://github.com/kryptokrates/nektar">GitHub &amp; Windows installer ↗</a></small></p></div></body></html>`,
		card["receiptCount"], card["earnedSats"], html.EscapeString(netName),
		card["receiptCount"], card["earnedSats"], html.EscapeString(netName),
		html.EscapeString(idPub),
		html.EscapeString(netName),
		card["receiptCount"], card["earnedSats"], html.EscapeString(reasoning.TruthNote),
	)
}

func (a *App) allowVerifyIP(r *http.Request) bool {
	return allowRateLimitedIP(&a.verifyRateMu, a.verifyRateIPs, &a.verifyRateLastPrune, extractClientIP(r), ipRateLimit{
		limit:     60,
		windowSec: 60,
		maxKeys:   maxRateLimitKeys,
	})
}

func (a *App) acquireVerifySlot(ctx context.Context) (func(), bool) {
	if a.verifySem == nil {
		return func() {}, true
	}
	select {
	case a.verifySem <- struct{}{}:
		return func() { <-a.verifySem }, true
	default:
	}
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case a.verifySem <- struct{}{}:
		return func() { <-a.verifySem }, true
	case <-ctx.Done():
		return nil, false
	case <-timer.C:
		return nil, false
	}
}

func parseVerifyPostBody(r *http.Request, tok *string, asOfBlock *int64) {
	var body struct {
		Token     string `json:"token"`
		Receipt   string `json:"receipt"`
		AsOfBlock int64  `json:"asOfBlock,omitempty"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&body) != nil {
		return
	}
	if *tok == "" {
		*tok = strings.TrimSpace(body.Token)
		if *tok == "" {
			*tok = strings.TrimSpace(body.Receipt)
		}
	}
	if body.AsOfBlock > 0 {
		*asOfBlock = body.AsOfBlock
	}
}

func (a *App) handleVerifyReceipt(w http.ResponseWriter, r *http.Request) {
	// Safe read-only CORS so /v1/embed/provenance.js can fetch public/redacted receipt JSON on any web page.
	// Private receipts on authenticated nodes remain strictly redacted below unless authorized.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Accept")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !a.allowVerifyIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}
	releaseVerify, ok := a.acquireVerifySlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "verification capacity busy; retry shortly"})
		return
	}
	defer releaseVerify()
	a.verifyViews.Add(1)
	tok := strings.TrimSpace(r.PathValue("token"))
	if tok == "" {
		tok = strings.TrimSpace(r.URL.Query().Get("r"))
	}
	var asOfBlock int64
	if rawBlock := strings.TrimSpace(r.URL.Query().Get("asOfBlock")); rawBlock != "" {
		if parsed, err := strconv.ParseInt(rawBlock, 10, 64); err == nil && parsed > 0 {
			asOfBlock = parsed
		}
	}
	if r.Method == http.MethodPost {
		parseVerifyPostBody(r, &tok, &asOfBlock)
	}
	authRequired := a.authConfigured()
	brcAuth, brcOK := a.brc104CallerAuth(r.Context())
	rawTok := a.extractToken(r)
	isAuthed := !authRequired || brcOK || a.tokenMatches(rawTok, false)
	isOperator := !authRequired || (brcOK && brcAuth.IsOperator) || a.isOperatorToken(rawTok)
	verPrincipal := policy.Principal{Type: "Agent", ID: "verifier", Level: 0}
	if isOperator {
		verPrincipal = policy.Principal{Type: "Agent", ID: "owner", Level: 100}
	}
	ver, err := a.mem.VerifyReceiptAuthorized(r.Context(), tok, asOfBlock, verPrincipal)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if (ver == nil || !ver.OK) &&
		strings.HasPrefix(tok, "nektarr1.") &&
		strings.TrimSpace(r.Header.Get(headerNoCompanionForward)) != "1" &&
		(isAuthed || core.IsStrictDirectLoopback(r)) {
		if compVer := a.tryVerifyCompanionReceipt(r.Context(), tok); compVer != nil && compVer.OK {
			ver = compVer
		}
	}
	if a.denyList != nil && ver != nil {
		if reason, blocked := a.denyList.Check(policy.DenyKindSHA256, ver.ReceiptHash); blocked {
			a.denyList.WriteHTTP451(w, reason)
			return
		}
		if ver.Receipt != nil && ver.Receipt.IssuerPub != "" {
			if reason, blocked := a.denyList.Check(policy.DenyKindPubKey, ver.Receipt.IssuerPub); blocked {
				a.denyList.WriteHTTP451(w, reason)
				return
			}
		}
		if ver.Receipt != nil && a.mem != nil && a.mem.DB() != nil {
			for _, ref := range ver.Receipt.FragmentRefs {
				f, fErr := a.mem.DB().GetFragment(ref.Shard, ref.Seq) //nolint:contextcheck // store.DB has no ctx
				if fErr != nil {
					continue
				}
				var prov core.Provenance
				if len(f.Provenance) > 0 {
					if parsed, pErr := core.ParseProvenance(f.Provenance); pErr == nil {
						prov = parsed
					}
				}
				for _, pair := range [][2]string{
					{policy.DenyKindTxID, f.AnchorTxID},
					{policy.DenyKindSHA256, f.Leaf},
					{policy.DenyKindSHA256, f.CommitHash},
					{policy.DenyKindPubKey, prov.SignerPub},
				} {
					if pair[1] != "" {
						if reason, blocked := a.denyList.Check(pair[0], pair[1]); blocked {
							a.denyList.WriteHTTP451(w, reason)
							return
						}
					}
				}
			}
		}
	}
	if ver != nil && ver.Receipt != nil && ver.Receipt.PrivateCitations && !isAuthed {
		redacted := *ver.Receipt
		redacted.Answer = "[redacted private receipt — authenticate to view plaintext]"
		redacted.FragmentRefs = nil
		redacted.Derivations = nil
		redacted.GroundedClaims = nil
		verCp := *ver
		verCp.Receipt = &redacted
		ver = &verCp
	}
	if r.Method == http.MethodGet && strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "bundle") {
		if !isOperator {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "operator authentication required to export audit bundle"})
			return
		}
		bundle, bErr := a.mem.ExportAuditBundleWithOpts(r.Context(), tok, judge.ExportAuditOptions{
			AllowUnanchored: true,
			DiscloseOnlyMe:  false,
		})
		if bErr != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": bErr.Error()})
			return
		}
		writeJSON(w, http.StatusOK, bundle)
		return
	}
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") && !strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeLocalReceiptHTMLCard(w, tok, ver)
		return
	}
	a.writeVerifyReceiptJSONWithAsOf(w, ver, asOfBlock)
}

func writeLocalReceiptHTMLCard(w http.ResponseWriter, tok string, ver *judge.ReceiptVerification) {
	statusLabel := "UNVERIFIED"
	statusColor := "#f87171"
	reason := ""
	truthNote := reasoning.TruthNote
	if ver != nil {
		if ver.OK {
			statusLabel = "VERIFIED LOCALLY"
			statusColor = "#4ade80"
		}
		reason = strings.TrimSpace(ver.Reason)
		if strings.TrimSpace(ver.TruthNote) != "" {
			truthNote = ver.TruthNote
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"/><meta name="viewport" content="width=device-width,initial-scale=1"/><title>Nektar Receipt · %s</title><style>body{margin:0;padding:32px 16px;background:#161312;color:#f6f1e7;font:15px/1.6 system-ui,sans-serif;display:flex;justify-content:center}.c{max-width:620px;width:100%%;background:#221e1d;border:1px solid rgba(246,241,231,.12);border-radius:14px;padding:24px}.s{color:%s;font-weight:700;font-size:14px}code{display:block;margin:12px 0;padding:10px 12px;background:#110e0d;border-radius:8px;word-break:break-all;font:13px/1.5 ui-monospace,monospace;color:#d8cfc2}.m{color:#a3998d;font-size:13px;margin-top:12px}</style></head><body><main class="c"><div class="s">● %s</div><code>%s</code><p class="m">%s</p><p class="m">%s</p></main></body></html>`,
		html.EscapeString(statusLabel),
		statusColor,
		html.EscapeString(statusLabel),
		html.EscapeString(tok),
		html.EscapeString(reason),
		html.EscapeString(truthNote),
	)
}

const headerNoCompanionForward = "X-Nektar-No-Companion-Forward"

func (a *App) resolveCompanionMemoryTarget() (*url.URL, string) {
	netName := "main"
	if a.mem != nil && a.mem.Chain() != nil && strings.TrimSpace(a.mem.Chain().Network()) != "" {
		netName = strings.ToLower(strings.TrimSpace(a.mem.Chain().Network()))
	}
	rawURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if rawURL == "" {
		if netName == "testnet" {
			rawURL = "http://127.0.0.1:18432"
		} else {
			rawURL = "http://127.0.0.1:18422"
		}
	}
	u, err := url.Parse(strings.TrimRight(rawURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !isLoopbackURL(u.String()) {
		if netName == "testnet" {
			u, _ = url.Parse("http://127.0.0.1:18432")
		} else {
			u, _ = url.Parse("http://127.0.0.1:18422")
		}
	}
	tok := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_TOKEN"))
	if tok == "" {
		if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			sub := "main"
			if netName == "testnet" {
				sub = "test"
			}
			if rawTok, rErr := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")); rErr == nil {
				tok = strings.TrimSpace(string(rawTok))
			}
		}
	}
	return u, tok
}

func (a *App) tryVerifyCompanionReceipt(ctx context.Context, tok string) *judge.ReceiptVerification {
	if a.mem == nil || a.mem.Chain() == nil {
		return nil
	}
	netName := strings.ToLower(strings.TrimSpace(a.mem.Chain().Network()))
	explicitURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if explicitURL == "" && (netName == "" || netName == "memory" || netName == "regtest") {
		return nil
	}
	target, compTok := a.resolveCompanionMemoryTarget()
	if target == nil {
		return nil
	}
	body, _ := json.Marshal(map[string]string{"token": tok})
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, target.String()+"/v1/verify", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(headerNoCompanionForward, "1")
	if compTok != "" {
		req.Header.Set("Authorization", "Bearer "+compTok)
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var env struct {
		judge.ReceiptVerification
		ReceiptVerify *judge.ReceiptVerification `json:"receiptVerify"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return nil
	}
	if env.ReceiptVerify != nil && env.ReceiptVerify.OK {
		return env.ReceiptVerify
	}
	if env.OK {
		return &env.ReceiptVerification
	}
	return nil
}

func (a *App) checkAuditBundleDenyList(w http.ResponseWriter, bundle *judge.AuditBundle, receiptHash string) bool {
	if a.denyList == nil {
		return false
	}
	if reason, blocked := a.denyList.Check(policy.DenyKindSHA256, receiptHash); blocked {
		a.denyList.WriteHTTP451(w, reason)
		return true
	}
	if bundle.Receipt.IssuerPub != "" {
		if reason, blocked := a.denyList.Check(policy.DenyKindPubKey, bundle.Receipt.IssuerPub); blocked {
			a.denyList.WriteHTTP451(w, reason)
			return true
		}
	}
	for _, ev := range bundle.Citations {
		anchorTxID := ""
		if ev.Proof != nil {
			anchorTxID = ev.Proof.Anchor.TxID
		}
		for _, pair := range [][2]string{
			{policy.DenyKindTxID, anchorTxID},
			{policy.DenyKindSHA256, ev.Leaf},
			{policy.DenyKindSHA256, ev.CommitHash},
		} {
			if pair[1] == "" {
				continue
			}
			if reason, blocked := a.denyList.Check(pair[0], pair[1]); blocked {
				a.denyList.WriteHTTP451(w, reason)
				return true
			}
		}
	}
	return false
}

func buildAuditBundleCitationViews(bundle *judge.AuditBundle) []map[string]any {
	citations := make([]map[string]any, 0, len(bundle.Receipt.FragmentRefs))
	for _, ref := range bundle.Receipt.FragmentRefs {
		key := fmt.Sprintf("%s#%d", ref.Shard, ref.Seq)
		ev, exists := bundle.Citations[key]
		if !exists {
			continue
		}
		txid := ""
		var height int64
		if ev.Proof != nil {
			txid = ev.Proof.Anchor.TxID
			height = judge.ExtractBlockHeightFromBEEF(ev.Proof.AnchorBEEF)
		}
		preview := strings.TrimSpace(string(ev.Data))
		if len(preview) > 240 {
			preview = preview[:240] + "…"
		}
		entry := map[string]any{
			"shard":           ev.Shard,
			"seq":             ev.Seq,
			"anchorTxId":      txid,
			"blockHeight":     height,
			"commitHash":      ev.CommitHash,
			"unanchoredDraft": ev.UnanchoredDraft,
			"preview":         preview,
		}
		if ref.Claim.HasIndex() {
			entry["claim"] = ref.Claim.Index()
		}
		if len(ev.DisclosedOpenings) > 0 {
			entry["disclosedClaims"] = len(ev.DisclosedOpenings)
		}
		citations = append(citations, entry)
	}
	return citations
}

func (a *App) handleVerifyAuditBundle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !a.allowVerifyIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}
	releaseVerify, ok := a.acquireVerifySlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "verification capacity busy; retry shortly"})
		return
	}
	defer releaseVerify()
	a.verifyViews.Add(1)

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "verdict": "red", "error": "read .receipt.json body: " + err.Error()})
		return
	}
	var env struct {
		Bundle            *judge.AuditBundle `json:"bundle"`
		OfflineStructural *bool               `json:"offlineStructural"`
		AllowUnanchored   *bool               `json:"allowUnanchored"`
		ZipBase64         string              `json:"zipBase64"`
	}
	var bundle judge.AuditBundle
	var reqOffline, reqAllowUnanchored bool
	var pairedZipBase64 string
	if json.Unmarshal(rawBody, &env) == nil && env.Bundle != nil {
		bundle = *env.Bundle
		if env.OfflineStructural != nil {
			reqOffline = *env.OfflineStructural
		}
		if env.AllowUnanchored != nil {
			reqAllowUnanchored = *env.AllowUnanchored
		}
		pairedZipBase64 = strings.TrimSpace(env.ZipBase64)
	} else if err := json.Unmarshal(rawBody, &bundle); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "verdict": "red", "error": "invalid .receipt.json payload: " + err.Error()})
		return
	}
	netName := ""
	memoryMode := false
	var tracker chaintracker.ChainTracker
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
		memoryMode = netName == "memory"
		tracker = a.mem.Chain().Tracker()
	}
	var resolveHandlePub func(context.Context, string) (string, error)
	if a.disc != nil {
		resolveHandlePub = a.resolveBundleSignerHandlePub(memoryMode)
	}
	ver, err := judge.VerifyAuditBundle(r.Context(), &bundle, judge.AuditVerifyOptions{
		Tracker:           tracker,
		OfflineStructural: memoryMode || reqOffline,
		AllowUnanchored:   memoryMode || reqAllowUnanchored,
		ExpectedNetwork:   netName,
		ResolveHandlePub:  resolveHandlePub,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "verdict": "red", "error": err.Error()})
		return
	}
	if ver != nil && a.checkAuditBundleDenyList(w, &bundle, ver.ReceiptHash) {
		return
	}
	var pairedReplay *verifycore.LawBookReplayResult
	if pairedZipBase64 != "" && bundle.Adjudication != nil && strings.TrimSpace(bundle.Adjudication.QueryAtom) != "" {
		if zipRaw, zErr := base64.StdEncoding.DecodeString(pairedZipBase64); zErr == nil && len(zipRaw) > 0 {
			if rr, rErr := verifycore.ReplayQueryAgainstLawBookZip(zipRaw, bundle.Adjudication.QueryAtom, bundle.Receipt.IssuerPub); rErr == nil {
				pairedReplay = rr
			}
		}
	}
	citations := buildAuditBundleCitationViews(&bundle)
	effNet := bundle.Receipt.Network
	if effNet == "" {
		effNet = bundle.Network
	}
	adjVerdict := ""
	adjQuery := ""
	if bundle.Adjudication != nil {
		adjVerdict = string(bundle.Adjudication.Verdict)
		adjQuery = bundle.Adjudication.QueryAtom
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                       ver.OK,
		"verdict":                  ver.Verdict,
		"adjudicationVerdict":      adjVerdict,
		"queryAtom":                adjQuery,
		"attestationOnly":          bundle.AttestationOnly,
		"honestyNote":              bundle.HonestyNote,
		"partiallyRedacted":        bundle.PartiallyRedacted,
		"adjudication":             bundle.Adjudication,
		"compiledOutput":           bundle.CompiledOutput,
		"independentReplay":        pairedReplay,
		"reason":                   ver.Reason,
		"bundleHash":               ver.BundleHash,
		"receiptHash":              ver.ReceiptHash,
		"receiptToken":             bundle.ReceiptToken,
		"network":                  effNet,
		"issuerPub":                bundle.Receipt.IssuerPub,
		"signerIdentityPub":        ver.SignerIdentityPub,
		"signerHandle":             ver.SignerHandle,
		"handleVerified":           ver.HandleVerified,
		"answer":                   bundle.Receipt.Answer,
		"claims":                   bundle.Receipt.GroundedClaims,
		"citations":                citations,
		"claimProofsVerified":      ver.ClaimProofsVerified,
		"premiseAncestorsVerified": ver.PremiseAncestorsVerified,
		"trustReport":              a.buildBundleTrustReport(&bundle, ver),
		"verification":             ver,
		"truthNote":                ver.TruthNote,
	})
}

func (a *App) resolveBundleSignerHandlePub(memoryMode bool) func(context.Context, string) (string, error) {
	return func(rCtx context.Context, handle string) (string, error) {
		if pin, ok := a.disc.GetHandlePin(handle); ok && pin.IdentityPubHex != "" {
			return pin.IdentityPubHex, nil
		}
		if rec, ok := a.disc.LocalClaimedHandle(); ok && strings.EqualFold(rec.Acct, handle) && rec.IdentityPubHex != "" {
			return rec.IdentityPubHex, nil
		}
		if memoryMode {
			return "", nil
		}
		hCtx, cancel := context.WithTimeout(rCtx, 4*time.Second)
		defer cancel()
		peer, rErr := a.disc.ResolveAgentCtx(hCtx, handle)
		if rErr != nil {
			if errors.Is(rErr, discovery.ErrHandleKeyChanged) {
				return "", rErr
			}
			return "", nil
		}
		return peer.Pub, nil
	}
}

func isBinaryArchiveContentType(ct string) bool {
	return strings.HasPrefix(ct, "application/zip") ||
		strings.HasPrefix(ct, "application/octet-stream") ||
		strings.HasPrefix(ct, "application/x-zip")
}

func readArchiveVerifyBody(r *http.Request) ([]byte, error) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if isBinaryArchiveContentType(ct) {
		return io.ReadAll(r.Body)
	}
	var in struct {
		ArchiveBase64 string `json:"archiveBase64,omitempty"`
		CapsuleBase64 string `json:"capsuleBase64,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return nil, err
	}
	b64 := strings.TrimSpace(in.ArchiveBase64)
	if b64 == "" {
		b64 = strings.TrimSpace(in.CapsuleBase64)
	}
	if b64 == "" {
		return nil, errors.New("archiveBase64 is required")
	}
	dec, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("invalid base64 archive: %w", err)
	}
	return dec, nil
}

func (a *App) handleVerifySpaceArchive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Nektar-CSRF")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !a.allowVerifyIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}
	releaseVerify, ok := a.acquireVerifySlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "verification capacity busy; retry shortly"})
		return
	}
	defer releaseVerify()
	r.Body = http.MaxBytesReader(w, r.Body, memrepo.MaxCapsuleDecodedBytes)
	raw, err := readArchiveVerifyBody(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	opts := verifycore.ArchiveVerifyOptions{
		OfflineStructural: a.mem == nil || a.mem.Chain().Network() == "memory",
	}
	if a.mem != nil && a.mem.Chain().Network() != "memory" {
		opts.Tracker = a.mem.Chain().Tracker()
	}
	rep, err := verifycore.VerifySpaceArchive(r.Context(), raw, opts)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if rep.OK && !rep.EncryptedVault {
		_, dagRep, dErr := memrepo.VerifyCapsuleStream(r.Context(), bytes.NewReader(raw), memrepo.CapsuleVerifyOpts{
			Objects:              a.mem.Objects(),
			Tracker:              opts.Tracker,
			MemoryMode:           opts.OfflineStructural,
			AllowMissingExternal: true,
		})
		if dErr != nil {
			rep.OK = false
			rep.Verdict = "red"
			rep.Reason = dErr.Error()
		} else if dagRep != nil && !dagRep.OK {
			rep.OK = false
			rep.Verdict = "red"
			rep.Reason = dagRep.Reason
		}
	}
	writeJSON(w, http.StatusOK, rep)
}
