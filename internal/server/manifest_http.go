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
	serveAsset := func(name, contentType string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			data, err := uiDistFS.ReadFile("ui_dist/" + name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.Header().Set("Content-Type", contentType)
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
		}
	}
	mux.HandleFunc("GET /app.webmanifest", serveAsset("manifest.json", "application/manifest+json; charset=utf-8"))
	mux.HandleFunc("GET /manifest.webmanifest", serveAsset("manifest.json", "application/manifest+json; charset=utf-8"))
	if a.cfg.Hub != nil || strings.TrimSpace(a.cfg.OverlayOrigin) != "" || strings.TrimSpace(os.Getenv("NEKTAR_OVERLAY_ORIGIN")) != "" {
		mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("format") == "pwa" {
				serveAsset("manifest.json", "application/manifest+json; charset=utf-8")(w, r)
				return
			}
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
		mux.HandleFunc("GET /manifest.json", serveAsset("manifest.json", "application/manifest+json; charset=utf-8"))
	}
	mux.HandleFunc("GET /favicon.ico", serveAsset("favicon.ico", "image/x-icon"))
	mux.HandleFunc("GET /icon-192.png", serveAsset("icon-192.png", "image/png"))
	mux.HandleFunc("GET /logo.svg", serveAsset("logo.svg", "image/svg+xml"))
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
