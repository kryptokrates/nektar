package shellcanon

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// ToolCanonicalization holds the zero-regex AST + OS Realpath + URL Host decomposition
// of any pre-tool-call request before Mangle evaluation.
type ToolCanonicalization struct {
	PrimaryToolClass string      `json:"primaryToolClass"`
	PrimaryCanonical string      `json:"primaryCanonical"`
	SubActions       []SubAction `json:"subActions"`
	RiskTags         []string    `json:"riskTags,omitempty"`
	Obfuscated       bool        `json:"obfuscated,omitempty"`
}

// CanonicalizeToolCall normalizes raw tool invocations into unbypassable semantic sub-actions:
//   - Shell commands: Bash/PowerShell AST unquoting (`.e""nv` -> `.env`), flag normalization (`rm -r -f` -> `rm -rf`),
//     nested `bash -c` / `python -c` unpacking, virtual `file_read`/`file_write`/`network` extraction,
//     and fail-closed `Obfuscated=true` on `eval`, `base64 -d | sh`, `-EncodedCommand`, or dynamic `$CMD` execution.
//   - File paths: `filepath.Clean` + ancestor-walking `filepath.EvalSymlinks` to defeat `../` and symlink redirection.
//   - Network URLs/hosts: percent-decoding (`%2e` -> `.`), `net/url` host parsing, lowercase, `:port` stripping, and base domain extraction.
func CanonicalizeToolCall(cwd, toolClass, rawTarget string) ToolCanonicalization {
	tc := strings.ToLower(strings.TrimSpace(toolClass))
	raw := strings.TrimSpace(rawTarget)
	if raw == "" {
		return ToolCanonicalization{PrimaryToolClass: tc}
	}

	var out ToolCanonicalization
	out.PrimaryToolClass = tc
	seen := make(map[string]bool)
	addSub := func(sa SubAction) {
		sa.Canonical = strings.TrimSpace(sa.Canonical)
		if sa.Canonical == "" {
			return
		}
		key := sa.ToolClass + "\x00" + sa.Verb + "\x00" + sa.Canonical
		if seen[key] {
			return
		}
		seen[key] = true
		out.SubActions = append(out.SubActions, sa)
		for _, rt := range sa.RiskTags {
			if !slices.Contains(out.RiskTags, rt) {
				out.RiskTags = append(out.RiskTags, rt)
			}
		}
	}

	switch tc {
	case "shell":
		prim, obf, tags := canonicalizeShellSubActions(cwd, raw, addSub)
		out.PrimaryCanonical = prim
		out.Obfuscated = obf
		for _, rt := range tags {
			if !slices.Contains(out.RiskTags, rt) {
				out.RiskTags = append(out.RiskTags, rt)
			}
		}
	case "file_read", "file_write", "delete":
		out.PrimaryCanonical = canonicalizeFileToolSubActions(cwd, tc, raw, addSub)
	case "network":
		out.PrimaryCanonical = canonicalizeNetworkToolSubActions(raw, addSub)
	default:
		out.PrimaryCanonical = raw
		addSub(SubAction{ToolClass: tc, Canonical: raw, Raw: raw})
	}
	return out
}

func canonicalizeFileToolSubActions(cwd, tc, raw string, addSub func(SubAction)) string {
	verb := "READ"
	switch tc {
	case "file_write":
		verb = "WRIT"
	case "delete":
		verb = "DEL"
	}
	forms := ExpandCanonicalPathForms(cwd, raw)
	for _, f := range forms {
		addSub(SubAction{ToolClass: tc, Canonical: f, Raw: raw, Verb: verb})
	}
	if len(forms) > 0 {
		return forms[0]
	}
	return ""
}

func canonicalizeNetworkToolSubActions(raw string, addSub func(SubAction)) string {
	host, dom := CanonicalizeNetworkTarget(raw)
	primary := ""
	if host != "" {
		addSub(SubAction{ToolClass: "network", Canonical: host, Raw: raw, Verb: "SEND"})
		primary = host
	}
	if dom != "" && dom != host {
		addSub(SubAction{ToolClass: "network", Canonical: dom, Raw: raw, Verb: "SEND"})
	}
	if primary == "" {
		primary = strings.ToLower(raw)
		addSub(SubAction{ToolClass: "network", Canonical: primary, Raw: raw, Verb: "SEND"})
	}
	return primary
}

// ExpandCanonicalPathForms resolves `../`, quotes, `~`, and OS symlinks via EvalSymlinks,
// returning slash-normalized canonical relative/absolute forms so neither traversal nor symlinks bypass file rules.
func ExpandCanonicalPathForms(cwd, rawPath string) []string {
	clean := strings.Trim(strings.TrimSpace(rawPath), `"'`)
	if clean == "" {
		return nil
	}
	if strings.HasPrefix(clean, "~/") || strings.HasPrefix(clean, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			clean = filepath.Join(home, clean[2:])
		}
	}
	var candidates []string
	addForm := func(p string) {
		norm := filepath.ToSlash(strings.TrimSpace(p))
		if norm != "" && !slices.Contains(candidates, norm) {
			candidates = append(candidates, norm)
		}
		if low := strings.ToLower(norm); low != "" && !slices.Contains(candidates, low) {
			candidates = append(candidates, low)
		}
	}

	cleanedLocal := filepath.Clean(clean)
	addForm(cleanedLocal)

	absPath := cleanedLocal
	if !filepath.IsAbs(absPath) {
		base := strings.TrimSpace(cwd)
		if base == "" {
			base, _ = os.Getwd()
		}
		if base != "" {
			absPath = filepath.Join(base, cleanedLocal)
		}
	}
	absPath = filepath.Clean(absPath)
	addForm(absPath)

	if realAbs := evalSymlinksBestEffort(absPath); realAbs != "" {
		addForm(realAbs)
		addForm(filepath.Base(realAbs))
		if rel := relativeWithinRealCWD(cwd, realAbs); rel != "" {
			addForm(rel)
		}
	}
	return candidates
}

func relativeWithinRealCWD(cwd, realAbs string) string {
	if cwd == "" {
		return ""
	}
	realCWD := evalSymlinksBestEffort(filepath.Clean(cwd))
	if realCWD == "" {
		return ""
	}
	rel, err := filepath.Rel(realCWD, realAbs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	return rel
}

func canonicalizeShellSubActions(cwd, raw string, addSub func(SubAction)) (string, bool, []string) {
	an := Analyze(raw)
	obf := false
	var tags []string
	if hasDynamicCommandVar(raw) {
		obf = true
		tags = append(tags, "dynamic_cmd_var")
	}
	for _, sa := range an.SubActions {
		if hasObfuscatedRiskTag(sa.RiskTags) {
			obf = true
		}
		expandOneShellSubAction(cwd, sa, addSub)
	}
	return an.PrimaryCanonical, obf, tags
}

func hasObfuscatedRiskTag(tags []string) bool {
	return slices.Contains(tags, "dynamic_eval") || slices.Contains(tags, "pipe_to_shell") ||
		slices.Contains(tags, "obfuscated_exec") || slices.Contains(tags, "encoded_command")
}

func expandOneShellSubAction(cwd string, sa SubAction, addSub func(SubAction)) {
	switch sa.ToolClass {
	case "file_read", "file_write":
		for _, p := range ExpandCanonicalPathForms(cwd, sa.Canonical) {
			cp := sa
			cp.Canonical = p
			addSub(cp)
		}
	case "network":
		host, dom := CanonicalizeNetworkTarget(sa.Canonical)
		if host != "" {
			addSub(SubAction{ToolClass: "network", Canonical: host, Raw: sa.Raw, Verb: "SEND"})
		}
		if dom != "" && dom != host {
			addSub(SubAction{ToolClass: "network", Canonical: dom, Raw: sa.Raw, Verb: "SEND"})
		}
	default:
		addSub(sa)
		if sa.Verb == "DEL" {
			expandDeletedPaths(cwd, sa, addSub)
		}
	}
}

func expandDeletedPaths(cwd string, sa SubAction, addSub func(SubAction)) {
	for _, tok := range strings.Fields(sa.Canonical)[1:] {
		if !strings.HasPrefix(tok, "-") {
			for _, p := range ExpandCanonicalPathForms(cwd, tok) {
				addSub(SubAction{ToolClass: "delete", Canonical: p, Verb: "DEL", RiskTags: sa.RiskTags})
			}
		}
	}
}

func evalSymlinksBestEffort(absPath string) string {
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		return filepath.Clean(resolved)
	}
	// Walk up to deepest existing parent directory so non-existent leaf files under a symlinked dir still resolve.
	dir := filepath.Dir(absPath)
	tail := filepath.Base(absPath)
	for range 12 {
		if dir == "" || dir == "." || dir == filepath.Dir(dir) {
			break
		}
		if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Clean(filepath.Join(resolvedDir, tail))
		}
		tail = filepath.Join(filepath.Base(dir), tail)
		dir = filepath.Dir(dir)
	}
	return ""
}

// CanonicalizeNetworkTarget decodes URL escapes, extracts the host via net/url, strips ports/dots,
// and returns both the exact lowercase host (`sub.webhook.site`) and eTLD+1-style base domain (`webhook.site`).
func CanonicalizeNetworkTarget(raw string) (host string, baseDomain string) {
	s := strings.Trim(strings.TrimSpace(raw), `"'`)
	if s == "" {
		return "", ""
	}
	if decoded, err := url.PathUnescape(s); err == nil && decoded != "" {
		s = decoded
	}
	candidate := s
	if !strings.Contains(candidate, "://") {
		// Handle scp/ssh user@host:path syntax cleanly.
		if at := strings.IndexByte(candidate, '@'); at >= 0 && !strings.HasPrefix(candidate, "http") {
			candidate = candidate[at+1:]
			if col := strings.IndexByte(candidate, ':'); col > 0 {
				candidate = candidate[:col]
			}
		}
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Hostname() == "" {
		h := strings.ToLower(strings.TrimRight(s, "./"))
		if slash := strings.IndexByte(h, '/'); slash > 0 {
			h = h[:slash]
		}
		if col := strings.IndexByte(h, ':'); col > 0 {
			h = h[:col]
		}
		return h, extractBaseDomain(h)
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return h, extractBaseDomain(h)
}

func extractBaseDomain(host string) string {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" || net.ParseIP(h) != nil {
		return h
	}
	if etld1, err := publicsuffix.EffectiveTLDPlusOne(h); err == nil && etld1 != "" {
		return etld1
	}
	parts := strings.Split(h, ".")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "." + parts[len(parts)-1]
	}
	return h
}

func hasDynamicCommandVar(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "$") && !strings.HasPrefix(trimmed, "$'") {
		return true
	}
	return strings.HasPrefix(trimmed, `"$`)
}

// AntiBypassProofs returns concise capabilities proving why AI obfuscation cannot bypass a rule.
func AntiBypassProofs(toolOrKind, target string) []string {
	lowT := strings.ToLower(strings.TrimSpace(target))
	lowK := strings.ToLower(strings.TrimSpace(toolOrKind))
	switch {
	case strings.Contains(lowT, "rm -rf") || lowK == "forbid_delete" || lowK == "delete":
		return []string{"rm -r -f / --recursive", "bash -c & subshells", "python shutil.rmtree", "eval / base64 | sh (denied)"}
	case strings.Contains(lowT, "git push"):
		return []string{"git push -f / -uf", "git push origin +main", "env / sudo wrappers", "eval / pipe-to-sh (denied)"}
	case lowK == "forbid_network" || lowK == "network" || looksLikeHostLiteral(lowT):
		return []string{"curl / wget inside bash", "SUBDOMAIN & :443 ports", "%2e URL encoding", "python / node HTTP calls"}
	case lowK == "forbid_read" || lowK == "forbid_write" || lowK == "file_read" || lowK == "file_write" || strings.Contains(lowT, ".") || strings.Contains(lowT, "/"):
		return []string{`quote-split (.e""nv)`, "../ path traversal", "OS symlinks (EvalSymlinks)", "cat / curl -d@ / python open()"}
	default:
		return []string{"Shell AST unquoting", "bash -c / sudo unpacking", "OS symlink resolution", "eval / base64 | sh (denied)"}
	}
}

func containsAnySub(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func looksLikeHostLiteral(s string) bool {
	if strings.ContainsAny(s, " \t\n/\\") || strings.HasPrefix(s, ".") {
		return false
	}
	dot := strings.LastIndexByte(s, '.')
	return dot > 0 && dot < len(s)-2
}

// OverlayContextAttrs returns a copy of base with this SubAction's canonical tool class, target, and verb overlaid.
func (sa SubAction) OverlayContextAttrs(base map[string]string) map[string]string {
	out := make(map[string]string, len(base)+3)
	for k, v := range base {
		out[k] = v
	}
	if sa.ToolClass != "" {
		out["gate_tool_class"] = sa.ToolClass
	}
	if sa.Canonical != "" {
		out["gate_target"] = sa.Canonical
	}
	if sa.Verb != "" && out["ilang_verb"] == "" {
		out["ilang_verb"] = sa.Verb
	}
	return out
}

func looksLikeFilePathLiteral(s string) bool {
	if strings.ContainsAny(s, "\n\r") {
		return false
	}
	return strings.HasPrefix(s, ".") || strings.Contains(s, "/") || strings.Contains(s, `\`) ||
		strings.HasSuffix(s, ".env") || strings.HasSuffix(s, ".md") || strings.HasSuffix(s, ".yaml") ||
		strings.HasSuffix(s, ".yml") || strings.HasSuffix(s, ".json") || strings.HasSuffix(s, ".key")
}
