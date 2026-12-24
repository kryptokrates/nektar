package glasswall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/shellcanon"
)

const (
	// AllowPredicateFact marks an owner-committed glasswall Allow Always entry in the Law Book.
	AllowPredicateFact = "glasswall_allow"
	// RevokedPredicateFact marks an append-only retraction of a glasswall Allow Always rule.
	RevokedPredicateFact = "revoked_glasswall_allow"
)

var dangerousBinaries = map[string]bool{
	"rm": true, "rd": true, "rmdir": true, "del": true, "erase": true,
	"sudo": true, "doas": true, "pkexec": true, "runas": true, "su": true,
	"curl": true, "wget": true, "ssh": true, "scp": true, "rsync": true,
	"chmod": true, "chown": true, "chgrp": true, "eval": true, "exec": true,
	"dd": true, "mkfs": true, "kill": true, "pkill": true, "nc": true,
	"netcat": true, "socat": true, "find": true, "tee": true, "xargs": true,
	"env": true, "command": true, "builtin": true, "nohup": true, "time": true,
	"nice": true, "ionice": true, "stdbuf": true, "timeout": true,
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
	"ash": true, "fish": true, "pwsh": true, "powershell": true, "cmd": true,
	"python": true, "python3": true, "node": true, "deno": true, "bun": true,
	"ruby": true, "perl": true, "php": true, "iex": true, "invoke-expression": true,
}

var subcommandBinaries = map[string]bool{
	"git": true, "go": true, "npm": true, "pnpm": true, "yarn": true,
	"cargo": true, "uv": true, "pytest": true, "make": true, "dotnet": true,
	"kubectl": true, "docker": true, "terraform": true,
}

var forbiddenSubcommands = map[string]bool{
	"git push": true, "git reset": true, "git clean": true, "git config": true,
	"git alias": true, "git rebase": true, "git filter-branch": true,
	"git archive": true, "git submodule": true, "go run": true, "go install": true,
	"go generate": true, "npm run": true, "npm exec": true, "npm install": true,
	"pnpm run": true, "pnpm exec": true, "yarn run": true, "cargo run": true,
	"cargo install": true, "docker exec": true, "docker run": true,
	"kubectl exec": true, "kubectl apply": true, "kubectl delete": true,
	"terraform apply": true, "terraform destroy": true,
}

var forbiddenFlagPrefixes = []string{
	"-exec", "-execdir", "-ok", "-okdir",
	"--exec", "--upload-pack", "--receive-pack", "--config",
	"--pager", "--ext-diff", "--git-dir", "--work-tree",
	"--eval", "-delete", "--force",
}

// ValidateAndExtractPrefix validates rawTarget using internal/shellcanon (mvdan.cc/sh/v3 AST parser)
// for shell actions or strict relative-path hygiene for file_read/file_write, returning a coarse
// safe prefix suitable for Law Book allow_tool compilation and opt-in learning.
func ValidateAndExtractPrefix(toolClass, rawTarget string) (string, error) {
	tc := strings.ToLower(strings.TrimSpace(toolClass))
	if tc == "" {
		tc = "shell"
	}
	trimmed := strings.TrimSpace(rawTarget)
	if trimmed == "" {
		return "", errors.New("glasswall: empty target")
	}
	if strings.ContainsAny(trimmed, "\r\n\x00*?") {
		return "", errors.New("glasswall: target contains forbidden control or wildcard characters")
	}
	switch tc {
	case "file_read", "file_write":
		return validateFilePrefix(trimmed)
	case "shell":
		return validateShellPrefix(trimmed)
	default:
		return "", fmt.Errorf("glasswall: unsupported tool class %q for prefix allowlist", tc)
	}
}

func validateFilePrefix(raw string) (string, error) {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	if strings.HasPrefix(norm, "/") || (len(norm) >= 2 && norm[1] == ':') {
		return "", errors.New("glasswall: file prefix must be workspace-relative")
	}
	if strings.Contains(norm, "..") {
		return "", errors.New("glasswall: file prefix must not traverse parent directories")
	}
	low := strings.ToLower(norm)
	for _, secret := range []string{".env", ".ssh", ".nektar", "creds", "wallet", "browser_vault", "id_rsa", "id_ed25519"} {
		if strings.Contains(low, secret) {
			return "", fmt.Errorf("glasswall: file prefix touches protected marker %q", secret)
		}
	}
	cleaned := filepath.ToSlash(filepath.Clean(norm))
	if cleaned == "." || cleaned == "" {
		return "", errors.New("glasswall: refusing workspace-root wildcard prefix")
	}
	if strings.HasSuffix(norm, "/") && !strings.HasSuffix(cleaned, "/") {
		cleaned += "/"
	}
	return cleaned, nil
}

func validateShellPrefix(trimmed string) (string, error) {
	for _, tok := range []string{";", "&&", "||", "|", "`", "$(", ">", "<", "(", ")"} {
		if strings.Contains(trimmed, tok) {
			return "", fmt.Errorf("glasswall: compound or dynamic shell syntax %q is not allowlistable", tok)
		}
	}
	analysis := shellcanon.Analyze(trimmed)
	if analysis.ParseFailed {
		return "", errors.New("glasswall: shell command failed AST parse")
	}
	if len(analysis.RiskTags) > 0 {
		return "", fmt.Errorf("glasswall: shell command carries risk tag(s): %s", strings.Join(analysis.RiskTags, ","))
	}
	if len(analysis.SubActions) != 1 || analysis.SubActions[0].ToolClass != "shell" {
		return "", fmt.Errorf("glasswall: expected exactly 1 shell AST action, got %d", len(analysis.SubActions))
	}

	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return "", errors.New("glasswall: empty shell command")
	}
	if hasForbiddenShellFlag(fields) {
		return "", errors.New("glasswall: command contains forbidden code-execution or override flag")
	}
	bin := strings.ToLower(filepath.Base(strings.ReplaceAll(fields[0], `\`, "/")))
	bin = strings.TrimSuffix(bin, ".exe")
	if !isSafeToken(bin) || dangerousBinaries[bin] {
		return "", fmt.Errorf("glasswall: binary %q is not eligible for prefix allowlisting", bin)
	}
	if subcommandBinaries[bin] && len(fields) >= 2 && isSafeToken(strings.ToLower(fields[1])) {
		prefix := bin + " " + strings.ToLower(fields[1])
		if forbiddenSubcommands[prefix] {
			return "", fmt.Errorf("glasswall: subcommand %q is not eligible for prefix allowlisting", prefix)
		}
		return prefix, nil
	}
	if subcommandBinaries[bin] {
		return "", fmt.Errorf("glasswall: %q requires an explicit safe subcommand", bin)
	}
	return bin, nil
}

func hasForbiddenShellFlag(fields []string) bool {
	for i, f := range fields {
		low := strings.ToLower(f)
		if i == 0 {
			continue
		}
		if low == "-c" || low == "-e" || low == "-f" || low == "-o" ||
			strings.HasPrefix(low, "-c=") || strings.HasPrefix(low, "-e=") ||
			strings.HasPrefix(low, "core.pager=") || strings.HasPrefix(low, "core.sshcommand=") ||
			strings.HasPrefix(low, "core.fsmonitor=") || strings.HasPrefix(low, "core.hookspath=") {
			return true
		}
		for _, pref := range forbiddenFlagPrefixes {
			if low == pref || strings.HasPrefix(low, pref+"=") {
				return true
			}
		}
	}
	return false
}

func isSafeToken(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// AllowRuleSpec specifies an owner-committed Law Book allow_tool rule.
type AllowRuleSpec struct {
	Agent           string
	PrincipalPubHex string
	Space           string
	AllProjects     bool
	ToolClass       string
	Prefix          string
}

// CompiledAllowRule is the deterministic Law Book shard payload produced by CompileAllowToolRule.
type CompiledAllowRule struct {
	RuleID          string   `json:"ruleId"`
	Agent           string   `json:"agent"`
	PrincipalPubHex string   `json:"principalPubHex,omitempty"`
	Shard           string   `json:"shard"`
	ToolClass       string   `json:"toolClass"`
	Prefix          string   `json:"prefix"`
	FactAtom        string   `json:"factAtom"`
	RuleClauses     []string `json:"ruleClauses"`
}

// CompileAllowToolRule validates spec and returns the exact Tier-0 Law Book fact and Horn clauses.
// Revocation is strictly append-only via CompileRevokeFact (`!revoked_glasswall_allow(ruleID)`).
func CompileAllowToolRule(spec AllowRuleSpec) (*CompiledAllowRule, error) {
	normAgent := NormalizeAgentID(spec.Agent)
	if normAgent == "" {
		return nil, errors.New("glasswall: agent id is required")
	}
	tc := strings.ToLower(strings.TrimSpace(spec.ToolClass))
	if tc == "" {
		tc = "shell"
	}
	prefix, err := ValidateAndExtractPrefix(tc, spec.Prefix)
	if err != nil {
		return nil, err
	}
	shard := strings.TrimSpace(spec.Space)
	if spec.AllProjects || shard == "" {
		shard = "safety"
	}
	pubHex := strings.ToLower(strings.TrimSpace(spec.PrincipalPubHex))
	sum := sha256.Sum256([]byte(normAgent + "\x00" + pubHex + "\x00" + shard + "\x00" + tc + "\x00" + prefix))
	ruleID := "gw-" + hex.EncodeToString(sum[:8])

	qID := reasoning.QuoteMangleString(ruleID)
	qAgent := reasoning.QuoteMangleString(normAgent)
	qTC := reasoning.QuoteMangleString(tc)
	qPref := reasoning.QuoteMangleString(prefix)

	pTerm := "P"
	if pubHex != "" {
		pTerm = reasoning.QuoteMangleString(pubHex)
	}
	factAtom := fmt.Sprintf(`%s(%s, %s, %s, %s)`, AllowPredicateFact, qID, qAgent, qTC, qPref)
	var clauses []string
	if tc == "shell" {
		qPrefSpace := reasoning.QuoteMangleString(prefix + " ")
		guards := buildShellAllowMangleGuards()
		clauses = []string{
			fmt.Sprintf(`allow_tool(%s, "shell", %s) :- req_tool(%s, "shell", %s), %s(%s, %s, "shell", %s), !%s(%s).`,
				pTerm, qPref, pTerm, qPref, AllowPredicateFact, qID, qAgent, qPref, RevokedPredicateFact, qID),
			fmt.Sprintf(`allow_tool(%s, "shell", T) :- req_tool(%s, "shell", T), %s(%s, %s, "shell", %s), !%s(%s), :string:starts_with(T, %s), %s.`,
				pTerm, pTerm, AllowPredicateFact, qID, qAgent, qPref, RevokedPredicateFact, qID, qPrefSpace, guards),
		}
	} else {
		clauses = []string{
			fmt.Sprintf(`allow_tool(%s, %s, T) :- req_tool(%s, %s, T), %s(%s, %s, %s, %s), !%s(%s), :string:starts_with(T, %s), !:string:contains(T, ".."), !:string:contains(T, "*").`,
				pTerm, qTC, pTerm, qTC, AllowPredicateFact, qID, qAgent, qTC, qPref, RevokedPredicateFact, qID, qPref),
		}
	}
	return &CompiledAllowRule{
		RuleID:          ruleID,
		Agent:           normAgent,
		PrincipalPubHex: pubHex,
		Shard:           shard,
		ToolClass:       tc,
		Prefix:          prefix,
		FactAtom:        factAtom,
		RuleClauses:     clauses,
	}, nil
}

// CompileRevokeFact returns the append-only Tier-0 retraction fact for ruleID.
func CompileRevokeFact(ruleID string) (string, error) {
	id := strings.TrimSpace(ruleID)
	if !strings.HasPrefix(id, "gw-") || len(id) < 8 {
		return "", fmt.Errorf("glasswall: invalid rule id %q", ruleID)
	}
	return fmt.Sprintf(`%s(%s)`, RevokedPredicateFact, reasoning.QuoteMangleString(id)), nil
}

// buildShellAllowMangleGuards embeds all shell bypass prohibitions directly inside the compiled
// Horn clause so direct /v1/adjudicate callers cannot bypass gate_cmd.go's Go AST pre-checks.
func buildShellAllowMangleGuards() string {
	forbidden := []string{
		";", "&&", "||", "|", "$(", "`", "\n", "\r", "(", ")", "<", ">", "*",
		"-exec", "-execdir", "--upload-pack", "--receive-pack", "--config",
		"--ext-diff", "--git-dir", "--work-tree", "--force",
		" -c ", " -c=", " -e ", " -e=", "--eval",
		"core.pager=", "core.sshcommand=", "core.fsmonitor=", "core.hookspath=",
	}
	parts := make([]string, 0, len(forbidden))
	for _, tok := range forbidden {
		quoted := reasoning.QuoteMangleString(tok)
		// mangle-go's ast.String.String() escapes \n but leaves literal CR (0x0d) unescaped;
		// mangle-go's lexer rejects \r, so emit the supported \x0d byte escape.
		quoted = strings.ReplaceAll(quoted, "\r", `\x0d`)
		parts = append(parts, fmt.Sprintf(`!:string:contains(T, %s)`, quoted))
	}
	return strings.Join(parts, ", ")
}
