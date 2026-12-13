package hooks

import (
	"bytes"
	"context"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/baum-ai/goredact"

	"github.com/kryptokrates/nektar/internal/policy"
)

const redactMarker = "[REDACTED-SECRET]"

var (
	redactOnce   sync.Once
	redactEngine *goredact.Engine
)

func sharedRedactEngine() *goredact.Engine {
	redactOnce.Do(func() {
		eng, err := goredact.New(goredact.Config{
			Profile: goredact.ProfileBalanced,
			Marker:  redactMarker,
		})
		if err == nil {
			redactEngine = eng
		}
	})
	return redactEngine
}

// RedactAndClassifyBytes streams raw through baum-ai/goredact (bounded fixed-size buffers, zero temp files)
// followed by Nektar's deterministic policy.Scrub PII/secret rules. It returns sanitized bytes that never
// contain confirmed hard secrets, plus hadSecret=true whenever any secret rule fired (triggering L80 auto-lock).
func RedactAndClassifyBytes(ctx context.Context, raw []byte) (sanitized []byte, hadSecret bool, rules []string) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	ruleSet := make(map[string]bool)
	cur := raw

	if eng := sharedRedactEngine(); eng != nil {
		var dst bytes.Buffer
		dst.Grow(len(raw))
		stats, err := eng.Redact(ctx, &dst, bytes.NewReader(raw))
		if err == nil {
			cur = dst.Bytes()
			if stats.Findings > 0 {
				hadSecret = true
				for rID := range stats.ByRule {
					ruleSet[rID] = true
				}
			}
		}
	}

	if utf8.Valid(cur) {
		sr := policy.Scrub(string(cur))
		if sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0 {
			hadSecret = true
			for _, rID := range sr.BlockedRules {
				ruleSet[rID] = true
			}
			// Replace lines containing residual blocked patterns that goredact didn't already replace.
			cur = scrubResidualBlockedLines(string(cur))
		} else if sr.SanitizedText != "" && sr.Verdict == policy.ScrubRedacted {
			cur = []byte(sr.SanitizedText)
		}
	}

	if len(ruleSet) > 0 {
		rules = make([]string, 0, len(ruleSet))
		for rID := range ruleSet {
			rules = append(rules, rID)
		}
		sort.Strings(rules)
	}
	return cur, hadSecret, rules
}

func scrubResidualBlockedLines(text string) []byte {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		sr := policy.Scrub(line)
		if sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0 {
			lines[i] = redactMarker
		} else if sr.SanitizedText != "" {
			lines[i] = sr.SanitizedText
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

var outboundExfilIndicators = []string{
	"curl ", "curl\t", "wget ", "invoke-webrequest", "invoke-restmethod",
	"http://", "https://", "nc ", "netcat ", "ncat ", "scp ", "rsync ",
	"printenv", "export ", "set-content",
}

// ContainsOutboundSecretExfil checks whether a shell/network tool payload attempts to transmit or dump
// a confirmed hard secret (used only when the user explicitly enables DockGrant.GuardSecrets).
func ContainsOutboundSecretExfil(ctx context.Context, raw []byte) (blocked bool, reason string) {
	if len(raw) == 0 {
		return false, ""
	}
	low := strings.ToLower(string(raw))
	hasOutbound := false
	for _, ind := range outboundExfilIndicators {
		if strings.Contains(low, ind) {
			hasOutbound = true
			break
		}
	}
	if !hasOutbound {
		return false, ""
	}
	_, hadSecret, rules := RedactAndClassifyBytes(ctx, raw)
	if !hadSecret {
		return false, ""
	}
	label := "secret"
	if len(rules) > 0 {
		label = strings.Join(rules, ", ")
	}
	return true, "Nektar Secret Guard blocked outbound command containing hard secret (" + label + ")"
}
