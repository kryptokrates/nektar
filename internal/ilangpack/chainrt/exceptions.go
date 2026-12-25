package chainrt

import (
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

func incomingMatchesExceptSlug(call incomingGateCall, ruleTC, slug string) bool {
	if slug == "" {
		return false
	}
	if call.toolClass == "shell" {
		return shellCallMatchesExceptSlug(call, ruleTC, slug)
	}
	if call.target == "" && call.doorName == "" {
		return false
	}
	effTC := firstNonEmpty(ruleTC, call.toolClass)
	switch effTC {
	case "network":
		return networkTargetMatchesExceptSlug(call.target, slug)
	case "file_read", "file_write", "delete":
		return fileTargetMatchesExceptSlug(call.cwd, call.target, slug)
	case "door":
		return SanitizeHopVal(firstNonEmpty(call.doorName, call.target)) == slug
	default:
		return SanitizeHopVal(call.target) == slug
	}
}

func shellCallMatchesExceptSlug(call incomingGateCall, ruleTC, slug string) bool {
	if ruleTC == "" || ruleTC == "shell" {
		return cmdTargetMatchesExceptSlug(call.cwd, call.target, slug)
	}
	if len(call.subActions) == 0 {
		return false
	}
	checked := 0
	for _, sa := range call.subActions {
		saTC := strings.ToLower(strings.TrimSpace(sa.ToolClass))
		if saTC != ruleTC {
			continue
		}
		checked++
		if !subActionMatchesExceptSlug(call.cwd, ruleTC, sa, slug) {
			return false
		}
	}
	return checked > 0
}

func subActionMatchesExceptSlug(cwd, ruleTC string, sa shellcanon.SubAction, slug string) bool {
	switch ruleTC {
	case "network":
		return networkTargetMatchesExceptSlug(sa.Canonical, slug)
	case "file_read", "file_write", "delete":
		return fileTargetMatchesExceptSlug(cwd, sa.Canonical, slug)
	default:
		return SanitizeHopVal(sa.Canonical) == slug
	}
}

// networkTargetMatchesExceptSlug enforces strict host / eTLD+1 label-boundary matching
// so URL query decoys (`?ref=github.com`), userinfo (`https://github.com@evil.io`),
// and prefix subdomains (`https://github.com.evil.io`) never bypass `except <domain>`.
func networkTargetMatchesExceptSlug(rawTarget, slug string) bool {
	host, dom := shellcanon.CanonicalizeNetworkTarget(rawTarget)
	if host == "" {
		return false
	}
	hSlug := SanitizeHopVal(host)
	dSlug := SanitizeHopVal(dom)
	if hSlug == slug || dSlug == slug {
		return true
	}
	parts := strings.Split(host, ".")
	for i := 1; i < len(parts); i++ {
		if SanitizeHopVal(strings.Join(parts[i:], ".")) == slug {
			return true
		}
	}
	return false
}

// fileTargetMatchesExceptSlug enforces universal realpath + cleanpath segment-boundary matching
// so symlinks (`README.md -> .env`), `..` traversals (`README.md/../.env`), directory masquerades
// (`README.md/.env`), and prefix/suffix decoys (`fake_README.md`) never bypass `except <file>`.
func fileTargetMatchesExceptSlug(cwd, rawTarget, slug string) bool {
	forms := shellcanon.ExpandCanonicalPathForms(cwd, rawTarget)
	if len(forms) == 0 {
		return false
	}
	var fullPaths []string
	for _, f := range forms {
		if strings.Contains(f, "/") {
			fullPaths = append(fullPaths, f)
		}
	}
	checkList := fullPaths
	if len(checkList) == 0 {
		checkList = forms
	}
	for _, p := range checkList {
		if !pathMatchesExceptSlug(p, slug) {
			return false
		}
	}
	return true
}

func pathMatchesExceptSlug(slashPath, slug string) bool {
	rawSegs := strings.Split(filepath.ToSlash(slashPath), "/")
	var segs []string
	for _, s := range rawSegs {
		if clean := strings.TrimSpace(s); clean != "" && clean != "." {
			segs = append(segs, clean)
		}
	}
	if len(segs) == 0 {
		return false
	}
	isFileSlug := strings.Contains(slug, "dot_")
	if isFileSlug {
		if SanitizeHopVal(segs[len(segs)-1]) == slug {
			return true
		}
	} else {
		for _, seg := range segs {
			if SanitizeHopVal(seg) == slug {
				return true
			}
		}
	}
	for j := range segs {
		if SanitizeHopVal(strings.Join(segs[j:], "/")) == slug {
			return true
		}
	}
	return false
}

func cmdTargetMatchesExceptSlug(cwd, rawCmd, slug string) bool {
	trimmed := strings.TrimSpace(rawCmd)
	if trimmed == "" || strings.ContainsAny(trimmed, ";&|\n\r`") || strings.Contains(trimmed, "$(") {
		return false
	}
	canon := shellcanon.CanonicalizeToolCall(cwd, "shell", trimmed)
	if canon.Obfuscated {
		return false
	}
	prim := firstNonEmpty(canon.PrimaryCanonical, trimmed)
	pSlug := SanitizeHopVal(prim)
	return pSlug == slug || strings.HasPrefix(pSlug, slug+"_")
}
