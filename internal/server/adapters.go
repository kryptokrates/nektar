package server

import (
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/dock"
)

func (a *App) registerAdapterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, buildOpenAPISpec(requestBaseURL(r)))
	})
	mux.HandleFunc("GET /v1/adapters/manifest", func(w http.ResponseWriter, _ *http.Request) {
		openclaw := dock.BundleFiles("openclaw")
		oPaths := make([]string, 0, len(openclaw))
		for _, f := range openclaw {
			oPaths = append(oPaths, f.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"v": 1,
			"adapters": map[string]any{
				"hermes":   map[string]any{"available": true, "mode": "mcp", "mcpUrl": "/mcp"},
				"openclaw": map[string]any{"available": len(openclaw) > 0, "files": oPaths},
				"skill":    map[string]any{"available": true, "path": "/v1/adapters/skill.md"},
			},
		})
	})
	mux.HandleFunc("GET /v1/adapters/skill.md", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(dock.SkillMarkdown())
	})
	mux.HandleFunc("GET /v1/adapters/bundle/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := strings.ToLower(strings.TrimSpace(r.PathValue("name")))
		if name != "openclaw" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown adapter bundle"})
			return
		}
		files := dock.BundleFiles(name)
		if len(files) == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "adapter bundle not found in this binary"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "files": files})
	})
}

func buildOpenAPISpec(baseURL string) map[string]any {
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "Nektar v0.1 Verifiable Agent Memory API",
			"version":     "0.1.0",
			"description": "Single-binary pure-Go agent memory anchored on BSV with SPV verification, Mangle PolicyDAG authorization, Google Mangle grounding, and MCP Streamable HTTP + OAuth 2.1.",
		},
		"servers": []map[string]string{{"url": baseURL}},
		"paths": map[string]any{
			"/v1/health":                            map[string]any{"get": map[string]any{"summary": "Liveness & network probe"}},
			"/healthz":                              map[string]any{"get": map[string]any{"summary": "Kubernetes liveness probe"}},
			"/readyz":                               map[string]any{"get": map[string]any{"summary": "Readiness probe"}},
			"/v1/status":                            map[string]any{"get": map[string]any{"summary": "Node, wallet, memory & market status"}},
			"/v1/metrics":                           map[string]any{"get": map[string]any{"summary": "Prometheus telemetry"}},
			"/v1/tools":                             map[string]any{"get": map[string]any{"summary": "List active MECE profile tools"}},
			"/v1/tools/{name}":                      map[string]any{"post": map[string]any{"summary": "Execute a Nektar tool by name"}},
			"/v1/remember":                          map[string]any{"post": map[string]any{"summary": "Commit a provenance-signed fragment"}},
			"/v1/recall":                            map[string]any{"post": map[string]any{"summary": "Recall hybrid-ranked, PolicyDAG-authorized fragments"}},
			"/v1/answer":                            map[string]any{"post": map[string]any{"summary": "Generate a Mangle-grounded answer with nektarr1.* receipt"}},
			"/v1/verify/{token}":                    map[string]any{"get": map[string]any{"summary": "Verify a nektarr1.* receipt (JSON or HTML)"}},
			"/v1/widgets/badge/{token}":             map[string]any{"get": map[string]any{"summary": "Embeddable SVG verification badge"}},
			"/v1/widgets/provenance.js":             map[string]any{"get": map[string]any{"summary": "Embeddable provenance inspector widget JS"}},
			"/v1/memories":                          map[string]any{"get": map[string]any{"summary": "List all Git-native Memories"}},
			"/v1/memories/{repo}":                   map[string]any{"get": map[string]any{"summary": "Inspect Memory summary, log, tree, and citing receipts"}},
			"/v1/memories/{repo}/log":               map[string]any{"get": map[string]any{"summary": "Commit history for a Memory"}},
			"/v1/memories/{repo}/tree":              map[string]any{"get": map[string]any{"summary": "PolicyDAG-authorized tree and blobs at a branch or commit"}},
			"/v1/memories/{repo}/diff":              map[string]any{"get": map[string]any{"summary": "Diff and unified patch between two commits"}},
			"/v1/memories/{repo}/commit":            map[string]any{"post": map[string]any{"summary": "Commit a file or fact to a Memory"}},
			"/v1/memories/{repo}/file":              map[string]any{"put": map[string]any{"summary": "Commit a file to a Memory"}, "delete": map[string]any{"summary": "Non-destructive git rm removing a file from branch HEAD"}},
			"/v1/memories/{repo}/branches":          map[string]any{"post": map[string]any{"summary": "Create a new branch (operator)"}},
			"/v1/memories/{repo}/merge":             map[string]any{"post": map[string]any{"summary": "Line-level 3-way LCA merge (operator)"}},
			"/v1/memories/{repo}/tags":              map[string]any{"get": map[string]any{"summary": "List checkpoint tags"}, "post": map[string]any{"summary": "Create a signed immutable tag (operator)"}},
			"/v1/memories/{repo}/prove-fields":      map[string]any{"post": map[string]any{"summary": "Generate an L1-bound MPE selective-disclosure proof"}},
			"/v1/memories/{repo}/rotate":            map[string]any{"post": map[string]any{"summary": "Rotate on-chain NektarAnchor owner key (operator)"}},
			"/v1/memories/{repo}/capsule":           map[string]any{"get": map[string]any{"summary": "Export a self-verifying Space .zip archive or .md Markdown (operator)"}},
			"/v1/memories/{repo}/checkout":          map[string]any{"post": map[string]any{"summary": "Export a working .git workspace on disk (operator)"}},
			"/v1/verify/archive":                    map[string]any{"post": map[string]any{"summary": "Offline verification of a standard Space .zip archive (Markdown + .nektar/proof.json)"}},
			"/v1/capsules/inspect":                  map[string]any{"post": map[string]any{"summary": "Read-only offline verification & diff preview of a Space .zip archive"}},
			"/v1/capsules/import":                   map[string]any{"post": map[string]any{"summary": "Import and optionally merge a verified Space .zip archive (operator)"}},
			"/v1/embeddings/status":                 map[string]any{"get": map[string]any{"summary": "Semantic recall embedding engine status"}},
			"/v1/embeddings/config":                 map[string]any{"post": map[string]any{"summary": "Configure semantic recall embedding engine (operator)"}},
			"/v1/embeddings/reindex":                map[string]any{"post": map[string]any{"summary": "Trigger semantic recall reindex (operator)"}},
			"/v1/runtime/invocations/{id}/resume":   map[string]any{"post": map[string]any{"summary": "Resume a paused workflow invocation (operator)"}},
			"/v1/runtime/invocations/{id}/restart":  map[string]any{"post": map[string]any{"summary": "Restart a workflow invocation as new (operator)"}},
			"/v1/runtime/invocations/{id}":          map[string]any{"delete": map[string]any{"summary": "Kill a stuck workflow invocation (operator)"}},
			"/v1/wallet/send":                       map[string]any{"post": map[string]any{"summary": "Send BSV (embedded wallet only; disabled in client mode)"}},
			"/v1/wallet/spendguard":                 map[string]any{"post": map[string]any{"summary": "Update SpendGuard limits (operator)"}},
			"/v1/hubs":                              map[string]any{"get": map[string]any{"summary": "List discovered & connected Hubs"}, "post": map[string]any{"summary": "Join an overlay Hub (operator)"}, "delete": map[string]any{"summary": "Leave an overlay Hub (operator)"}},
			"/v1/hubs/metrics-token":                map[string]any{"put": map[string]any{"summary": "Configure remote Hub metrics token (operator)"}},
			"/v1/policies":                          map[string]any{"get": map[string]any{"summary": "List active operator market spending policies (operator)"}, "post": map[string]any{"summary": "Create or update an operator spending policy (operator)"}},
			"/v1/policies/{id}":                     map[string]any{"delete": map[string]any{"summary": "Revoke an operator spending policy (operator)"}},
			"/mcp":                                  map[string]any{"post": map[string]any{"summary": "MCP Streamable HTTP transport (OAuth 2.1 / Bearer)"}},
			"/.well-known/nektar":                   map[string]any{"get": map[string]any{"summary": "Nektar discovery manifest"}},
			"/.well-known/oauth-protected-resource": map[string]any{"get": map[string]any{"summary": "MCP OAuth 2.1 Protected Resource Metadata"}},
		},
	}
}
