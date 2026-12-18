package server

import (
	"net/http"
	"os"
	"strings"

	"github.com/kryptokrates/nektar/internal/capmanifest"
)

func (a *App) resolvedOverlayOrigin(domainOrigin string) string {
	if o := strings.TrimRight(strings.TrimSpace(a.cfg.OverlayOrigin), "/"); o != "" {
		return o
	}
	if o := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_OVERLAY_ORIGIN")), "/"); o != "" {
		return o
	}
	if a.cfg.Hub != nil {
		port := strings.TrimSpace(os.Getenv("NEKTAR_HUB_PORT"))
		if port == "" {
			port = "18421"
		}
		return "http://127.0.0.1:" + port
	}
	return strings.TrimRight(strings.TrimSpace(domainOrigin), "/")
}

func requestOrigin(r *http.Request) string {
	scheme := "https"
	if r.TLS == nil && !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "http"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "127.0.0.1:18420"
	}
	return scheme + "://" + host
}

func (a *App) registerAppManifestRoutes(mux *http.ServeMux) {
	if a.cfg.Hub != nil || strings.TrimSpace(a.cfg.OverlayOrigin) != "" || strings.TrimSpace(os.Getenv("NEKTAR_OVERLAY_ORIGIN")) != "" {
		mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
			domOrigin := requestOrigin(r)
			ovOrigin := a.resolvedOverlayOrigin(domOrigin)
			if a.cfg.Hub != nil {
				doc := a.cfg.Hub.ManifestObject(domOrigin, ovOrigin)
				a.attachJudgePayPerUseManifest(doc, domOrigin)
				writeJSON(w, http.StatusOK, doc)
				return
			}
			doc := map[string]any{
				"metanet": map[string]any{
					"overlays": map[string]string{"ls_nektar": ovOrigin},
					"handles": map[string]any{
						"version": "1.0",
						"resolve": domOrigin + "/.well-known/metanet-handles/resolve",
					},
				},
			}
			a.attachJudgePayPerUseManifest(doc, domOrigin)
			writeJSON(w, http.StatusOK, doc)
		})
		mux.HandleFunc("GET /.well-known/metanet-handles/resolve", func(w http.ResponseWriter, r *http.Request) {
			if a.disc != nil {
				// Check registered handles on this host first, then delegate to mounted Hub handler if needed.
				handle := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("handle")))
				dom := strings.ToLower(strings.TrimSpace(r.Host))
				if handle != "" && dom != "" {
					if _, ok := a.disc.LookupRegisteredHandle(handle + "@" + dom); ok {
						a.disc.WellKnownHandleHandler(dom, "")(w, r)
						return
					}
				}
			}
			if a.cfg.Hub != nil {
				a.cfg.Hub.Handler().ServeHTTP(w, r)
				return
			}
			if a.disc != nil {
				a.disc.WellKnownHandleHandler("", "")(w, r)
				return
			}
			http.NotFound(w, r)
		})
		mux.Handle("POST /.well-known/metanet-handles/register", a.withBRC104Optional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if a.disc == nil {
				http.NotFound(w, r)
				return
			}
			authCaller := func(req *http.Request) (string, bool) {
				if who := brc104CallerFrom(req.Context()); who != nil && who.Hex != "" {
					return who.Hex, true
				}
				return "", false
			}
			a.disc.WellKnownHandleRegisterHandler("", "", authCaller)(w, r)
		})))
	} else {
		mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"name":   "nektar",
				"mode":   "headless",
				"mcp":    "/mcp",
				"health": "/v1/health",
			})
		})
	}
}

func (a *App) attachJudgePayPerUseManifest(doc map[string]any, domOrigin string) {
	if a.verdictStore == nil || a.verdictStore.VerdictPriceSats() == 0 {
		return
	}
	metanet, ok := doc["metanet"].(map[string]any)
	if !ok {
		return
	}
	nektarSec, ok := metanet["nektar"].(map[string]any)
	if !ok {
		nektarSec = map[string]any{}
		metanet["nektar"] = nektarSec
	}
	fp := ""
	if _, pinned, err := capmanifest.BuiltinManifestForProfile("judge"); err == nil {
		fp = pinned
	}
	nektarSec["adjudicate"] = map[string]any{
		"url":               strings.TrimRight(domOrigin, "/") + "/v1/adjudicate",
		"paymentProtocol":   "BRC-105",
		"paymentVersion":    "1.0",
		"verdictPriceSats":  a.verdictStore.VerdictPriceSats(),
		"brc179Fingerprint": fp,
	}
}
