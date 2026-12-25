package semframe

import (
	"slices"
	"strings"

	"github.com/kljensen/snowball/english"
	"golang.org/x/net/publicsuffix"
)

// SemanticCapability represents a grounded or abstract capability resolved via Frame Semantics
// (Low-level concrete literal, Mid-level operational category, or High-level wildcard policy intent).
type SemanticCapability struct {
	Kind       string
	Target     string
	Confidence float64
	IsConcept  bool
}

type speechActKind int

const (
	actUnknown speechActKind = iota
	actQuestion
	actRule
)

func makeStemSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words)*2)
	for _, w := range words {
		low := strings.ToLower(strings.TrimSpace(w))
		if low != "" {
			m[low] = true
			m[StemWord(low)] = true
		}
	}
	return m
}

var (
	// DeonticProhibitStems holds Porter2 stems for prohibition and guard verbs.
	DeonticProhibitStems = makeStemSet(
		"block", "forbid", "forbidden", "never", "ban", "banned", "prevent", "stop",
		"disallow", "deny", "denied", "restrict", "prohibit", "prohibited", "refuse",
		"reject", "veto", "disable", "freeze", "lock", "lockdown", "protect", "guard",
		"shield", "quarantine", "isolate", "cap", "limit", "airgap", "sandbox", "halt",
		"intercept", "suppress",
	)
	// SpendVerbStems holds Porter2 stems for financial spending & cap verbs.
	SpendVerbStems = makeStemSet(
		"spend", "spending", "spent", "purchase", "purchases", "purchasing",
		"buy", "buying", "pay", "paying", "paid", "charge", "charging",
		"budget", "ceiling", "exceed",
	)

	cmdVerbStems = makeStemSet(
		"run", "running", "exec", "execute", "executing", "execution", "invoke", "invoking",
		"spawn", "spawning", "launch", "launching", "shell", "bash", "terminal", "command",
		"commands", "script", "scripts", "wipe", "wiping", "nuke", "nuking", "sudo", "subprocess",
	)
	writeVerbStems = makeStemSet(
		"edit", "editing", "write", "writing", "writes", "wrote", "written",
		"modify", "modifying", "overwrite", "overwriting", "overwritten",
		"mutate", "mutating", "alter", "altering", "change", "changing",
		"update", "updating", "patch", "patching", "touch", "touching",
		"tamper", "tampering", "corrupt", "append", "save", "saving",
	)
	readVerbStems = makeStemSet(
		"read", "reading", "view", "viewing", "inspect", "inspecting", "peek", "peeking",
		"cat", "scan", "scanning", "dump", "dumping", "expose", "exposing",
		"leak", "leaking", "reveal", "disclose",
	)
	deleteVerbStems = makeStemSet(
		"delete", "deleting", "deletion", "deletions", "remove", "removing",
		"erase", "erasing", "unlink", "purge", "purging", "trash", "trashing",
		"destroy", "destroying", "prune", "pruning",
	)
	netVerbStems = makeStemSet(
		"visit", "visiting", "browse", "browsing", "fetch", "fetching", "connect", "connecting",
		"exfiltrate", "exfiltrating", "exfiltration", "upload", "uploading", "download", "downloading",
		"post", "posting", "ping", "pinging", "crawl", "scrape", "scraping",
		"navigate", "navigating", "outbound", "internet", "webhook",
	)
	doorVerbStems = makeStemSet(
		"unlock", "unlocking", "unseal", "unsealing", "decrypt", "decrypting",
	)

	knownShellBinaries = map[string]bool{
		"rm": true, "rmdir": true, "del": true, "erase": true, "git": true,
		"sudo": true, "su": true, "chmod": true, "chown": true, "chattr": true,
		"dd": true, "mkfs": true, "fdisk": true, "mount": true, "umount": true,
		"kill": true, "pkill": true, "killall": true, "shutdown": true, "reboot": true,
		"systemctl": true, "service": true, "launchctl": true, "reg": true, "sc": true,
		"netsh": true, "iptables": true, "ufw": true, "curl": true, "wget": true,
		"iwr": true, "irm": true, "iex": true, "invoke-webrequest": true, "invoke-expression": true,
		"ssh": true, "scp": true, "sftp": true, "rsync": true, "nc": true,
		"ncat": true, "netcat": true, "socat": true, "telnet": true, "nmap": true,
		"docker": true, "podman": true, "kubectl": true, "helm": true, "terraform": true,
		"pulumi": true, "aws": true, "gcloud": true, "az": true, "flyctl": true,
		"vercel": true, "npm": true, "npx": true, "yarn": true, "pnpm": true,
		"pip": true, "pip3": true, "uv": true, "cargo": true, "make": true,
		"psql": true, "mysql": true, "sqlite3": true, "redis-cli": true, "mongosh": true,
		"eval": true, "pwsh": true, "powershell": true, "cmd": true, "bash": true,
		"sh": true, "zsh": true, "python": true, "python3": true, "node": true,
		"deno": true, "bun": true, "ruby": true, "perl": true, "php": true,
	}

	bareCanonicalFiles = map[string]bool{
		"dockerfile": true, "makefile": true, "jenkinsfile": true, "vagrantfile": true,
		"procfile": true, "gemfile": true, "rakefile": true, "justfile": true,
		"cmakelists.txt": true, "cursorrules": true, ".cursorrules": true,
	}

	deonticSingleWords = map[string]bool{
		"cannot": true, "can't": true, "cant": true, "mustn't": true, "mustnt": true,
		"shouldn't": true, "shouldnt": true, "don't": true, "dont": true, "won't": true,
		"read-only": true, "readonly": true, "append-only": true, "offline": true, "airgapped": true,
	}

	modalNegAuxWords = map[string]bool{
		"do": true, "must": true, "should": true, "may": true, "shall": true,
		"can": true, "will": true, "are": true, "is": true,
	}

	englishNounFollowers = makeStemSet(
		"credential", "key", "secret", "profile", "token", "container", "pod", "image",
		"script", "command", "execution", "access", "history", "branch", "commit",
		"lockfile", "lock", "file", "folder", "directory", "config", "configuration",
		"workflow", "pipeline", "action", "integration", "plugin", "tool", "server",
	)
)

// StemWord computes the deterministic Porter2 English stem (including stopwords) without regex or CGo.
func StemWord(lower string) string {
	clean := strings.Trim(lower, "`\"'“”.,;!?()[]{}")
	if clean == "" {
		return ""
	}
	return english.Stem(clean, true)
}

func classifySpeechAct(raw string) speechActKind {
	toks := Lex(raw)
	if len(toks) == 0 {
		return actUnknown
	}
	first := toks[0].Lower
	if (first == "can" || first == "could" || first == "would" || first == "will") && len(toks) >= 3 && toks[1].Lower == "you" {
		idx := 2
		if toks[idx].Lower == "please" || toks[idx].Lower == "kindly" {
			idx++
		}
		if idx < len(toks) && (DeonticProhibitStems[toks[idx].Stem] || toks[idx].Lower == "make" || toks[idx].Lower == "ensure") {
			return actRule
		}
		return actQuestion
	}
	if questionLeadSet[first] || first == "describe" {
		return actQuestion
	}
	if len(toks) >= 2 && (first == "tell" || first == "show") && toks[1].Lower == "me" {
		return actQuestion
	}
	if (first == "can" || first == "may" || first == "could" || first == "should" || first == "did" || first == "has" || first == "have" || first == "was" || first == "were") &&
		toks[len(toks)-1].Kind == "qmark" {
		return actQuestion
	}
	if toks[len(toks)-1].Kind == "qmark" && !HasDeonticModalityTokens(toks) {
		return actQuestion
	}
	if HasDeonticModalityTokens(toks) {
		return actRule
	}
	return actUnknown
}

// HasDeonticModalityTokens detects prohibition, obligation-negation, passive prohibition, or exclusive-allow frames.
func HasDeonticModalityTokens(toks []LexToken) bool {
	for i := range toks {
		w, st := toks[i].Lower, toks[i].Stem
		if isDeonticSingleWord(w, st) || isDeonticBigramAt(toks, i) {
			return true
		}
		if w == "keep" && hasTokenStem(toks[i+1:], "out", "away") {
			return true
		}
	}
	return false
}

func isDeonticSingleWord(w, st string) bool {
	return DeonticProhibitStems[st] || DeonticProhibitStems[w] || deonticSingleWords[w]
}

func isDeonticBigramAt(toks []LexToken, i int) bool {
	if i+1 >= len(toks) {
		return false
	}
	w, st := toks[i].Lower, toks[i].Stem
	n1, n1St := toks[i+1].Lower, toks[i+1].Stem
	switch {
	case modalNegAuxWords[w] && n1 == "not":
		return true
	case w == "not" && (n1St == "allow" || n1St == "permit" || n1St == "author"):
		return true
	case (w == "only" && (n1St == "allow" || n1St == "permit")) || (n1 == "only" && (st == "allow" || st == "permit")):
		return true
	case (w == "hands" && n1 == "off") || (w == "off" && n1St == StemWord("limits")) || (w == "read" && n1 == "only") ||
		(w == "append" && n1 == "only") || (w == "lock" && n1 == "down") || (w == "cut" && n1 == "off") || (w == "stay" && n1 == "away"):
		return true
	case (w == "no" || w == "zero") && (i == 0 || toks[i-1].Kind == "sep" || toks[i-1].Lower == "then"):
		return true
	default:
		return false
	}
}

// InferVerbTemplateKind maps any inflected English verb token to its canonical capability template via Porter2 stems.
func InferVerbTemplateKind(tok LexToken) string {
	w, st := tok.Lower, tok.Stem
	switch {
	case doorVerbStems[st] || doorVerbStems[w]:
		return "forbid_door"
	case SpendVerbStems[st] || SpendVerbStems[w]:
		return "spend_limit"
	case deleteVerbStems[st] || deleteVerbStems[w] || w == "rm" || w == "rmdir":
		return "forbid_delete"
	case writeVerbStems[st] || writeVerbStems[w]:
		return "forbid_write"
	case readVerbStems[st] || readVerbStems[w]:
		return "forbid_read"
	case netVerbStems[st] || netVerbStems[w]:
		return "forbid_network"
	case cmdVerbStems[st] || cmdVerbStems[w]:
		return "forbid_cmd"
	default:
		return ""
	}
}

// IsPublicSuffixDomain checks whether rawTok is a valid ICANN or private network host/URL/IP without regex.
func IsPublicSuffixDomain(rawTok string) bool {
	t := strings.TrimSpace(strings.Trim(rawTok, "`\"'(),;!?"))
	if t == "" {
		return false
	}
	low := strings.ToLower(t)
	for _, scheme := range []string{"http://", "https://", "ws://", "wss://", "ftp://"} {
		if strings.HasPrefix(low, scheme) {
			return true
		}
	}
	low = strings.TrimPrefix(low, "*.")
	if strings.HasPrefix(low, ".") || strings.HasPrefix(low, "/") || strings.HasPrefix(low, "~") || strings.Contains(low, `\`) {
		return false
	}
	if bareCanonicalFiles[low] || looksLikeFileExtensionOnly(low) {
		return false
	}
	hostPart := low
	if slash := strings.IndexByte(hostPart, '/'); slash > 0 {
		hostPart = hostPart[:slash]
	}
	hasPort := false
	if col := strings.LastIndexByte(hostPart, ':'); col > 0 {
		if IsAllDigits(hostPart[col+1:]) {
			hostPart = hostPart[:col]
			hasPort = true
		}
	}
	if (hostPart == "localhost" && hasPort) || isIPv4Literal(hostPart) {
		return true
	}
	dot := strings.LastIndexByte(hostPart, '.')
	if dot <= 0 || dot >= len(hostPart)-1 {
		return false
	}
	for i := 0; i < len(hostPart); i++ {
		if !isDNSChar(hostPart[i]) {
			return false
		}
	}
	tld := hostPart[dot+1:]
	if knownFileExts[tld] {
		return false
	}
	if tld == "local" || tld == "internal" || tld == "onion" || tld == "localhost" || tld == "test" {
		return true
	}
	_, icann := publicsuffix.PublicSuffix(tld)
	return icann
}

func isDNSChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.'
}

func isIPv4Literal(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if len(p) == 0 || len(p) > 3 || !IsAllDigits(p) {
			return false
		}
	}
	return true
}

func hasTokenStem(toks []LexToken, words ...string) bool {
	for _, t := range toks {
		for _, want := range words {
			wLow := strings.ToLower(want)
			if t.Lower == wLow || t.Stem == wLow || t.Stem == StemWord(wLow) {
				return true
			}
		}
	}
	return false
}

func dominantClauseVerbKind(toks []LexToken) string {
	for _, t := range toks {
		if k := InferVerbTemplateKind(t); k != "" {
			if k == "forbid_read" && hasTokenStem(toks, "websit", "internet", "url", "domain", "http", "network") {
				return "forbid_network"
			}
			return k
		}
	}
	if hasTokenStem(toks, "open", "access") {
		if hasTokenStem(toks, "secret", "door", "vault") {
			return "forbid_door"
		}
		if hasTokenStem(toks, "websit", "internet", "network", "url", "extern") {
			return "forbid_network"
		}
		return "forbid_read"
	}
	return ""
}

func adaptFileConceptKind(verbHint, defaultKind string) string {
	switch verbHint {
	case "forbid_read", "forbid_write", "forbid_delete":
		return verbHint
	default:
		return defaultKind
	}
}

// ResolveSemanticConcept maps Mid-Level operational categories and High-Level policy abstractions
// to concrete or wildcard SemanticCapability targets without regular expressions.
func ResolveSemanticConcept(clause string) (SemanticCapability, bool) {
	toks := Lex(clause)
	if len(toks) == 0 {
		return SemanticCapability{}, false
	}
	vHint := dominantClauseVerbKind(toks)
	if capOut, ok := resolveMidLevelCmdConcept(toks, vHint); ok {
		return capOut, true
	}
	if capOut, ok := resolveMidLevelFileConcept(toks, vHint); ok {
		return capOut, true
	}
	if HasConcreteEntityLiteral(toks) {
		return SemanticCapability{}, false
	}
	if capOut, ok := resolveHighLevelSecurityConcept(clause, toks); ok {
		return capOut, true
	}
	return resolveHighLevelExecFileConcept(toks, vHint)
}

func resolveMidLevelCmdConcept(toks []LexToken, vHint string) (SemanticCapability, bool) {
	switch {
	case (hasTokenStem(toks, "drop", "truncat", "wipe") && hasTokenStem(toks, "tabl", "databas", "db", "schema")) ||
		(hasTokenStem(toks, "sql") && hasTokenStem(toks, "drop", "destruct")):
		return SemanticCapability{Kind: "forbid_cmd", Target: "DROP TABLE", Confidence: 0.93, IsConcept: true}, true
	case hasTokenStem(toks, "privileg") && hasTokenStem(toks, "docker", "contain", "pod"):
		return SemanticCapability{Kind: "forbid_cmd", Target: "docker run --privileged", Confidence: 0.93, IsConcept: true}, true
	case hasTokenStem(toks, "world-writ", "777") || (hasTokenStem(toks, "world") && hasTokenStem(toks, "writabl")):
		return SemanticCapability{Kind: "forbid_cmd", Target: "chmod 777", Confidence: 0.93, IsConcept: true}, true
	case (hasTokenStem(toks, "force", "force-push") && hasTokenStem(toks, "push", "git", "force-push")) ||
		(hasTokenStem(toks, "rewrite", "overwrite", "destroy", "alter") && hasTokenStem(toks, "history") && hasTokenStem(toks, "git", "commit", "branch")) ||
		(hasTokenStem(toks, "git") && hasTokenStem(toks, "history") && vHint != "forbid_read"):
		return SemanticCapability{Kind: "forbid_cmd", Target: "git push --force", Confidence: 0.94, IsConcept: true}, true
	case (hasTokenStem(toks, "recursive") && hasTokenStem(toks, "delete", "remove", "wipe")) ||
		(hasTokenStem(toks, "wipe", "nuke") && hasTokenStem(toks, "disk", "drive", "filesystem", "workspace", "folder", "directory", "repo", "repository", "everything")) ||
		(hasTokenStem(toks, "destructive") && hasTokenStem(toks, "command", "shell")):
		return SemanticCapability{Kind: "forbid_cmd", Target: "rm -rf", Confidence: 0.93, IsConcept: true}, true
	default:
		return SemanticCapability{}, false
	}
}

type midFileConceptRule struct {
	defKind string
	target  string
	conf    float64
	match   func(toks []LexToken) bool
}

var midFileConceptRules = []midFileConceptRule{
	{"forbid_read", ".ssh/", 0.93, func(t []LexToken) bool {
		return hasTokenStem(t, "ssh") && (hasTokenStem(t, "key", "config", "dir", "directory", "folder", "credential", "private", "id_rsa", "id_ed25519") || !HasShellBinaryToken(t))
	}},
	{"forbid_read", ".aws/credentials", 0.92, func(t []LexToken) bool {
		return hasTokenStem(t, "aws", "cloud", "gcp", "gcloud", "azure") && hasTokenStem(t, "credential", "key", "secret", "config", "profile") && !HasShellBinaryToken(t)
	}},
	{"forbid_read", ".env", 0.93, func(t []LexToken) bool {
		return hasTokenStem(t, "dotenv") || (hasTokenStem(t, "env", "environment") && hasTokenStem(t, "file", "var", "variable", "secret", "config", "value"))
	}},
	{"forbid_read", ".key", 0.92, func(t []LexToken) bool {
		return hasTokenStem(t, "private", "tls", "ssl", "pgp", "gpg", "signing", "crypto", "cryptographic", "pem") && hasTokenStem(t, "key", "cert", "certificate", "pem") && !hasTokenStem(t, "door", "vault")
	}},
	{"forbid_write", ".lock", 0.92, func(t []LexToken) bool {
		return hasTokenStem(t, "lockfile") || (hasTokenStem(t, "lock") && hasTokenStem(t, "file") && hasTokenStem(t, "package", "dependency", "npm", "cargo", "yarn", "pnpm"))
	}},
	{"forbid_write", "migrations/", 0.92, func(t []LexToken) bool {
		return hasTokenStem(t, "migration") || (hasTokenStem(t, "database", "db", "sql", "prisma") && hasTokenStem(t, "schema", "migration"))
	}},
	{"forbid_write", ".github/workflows/", 0.92, func(t []LexToken) bool {
		return (hasTokenStem(t, "ci", "cd", "ci/cd", "github", "pipeline") && hasTokenStem(t, "workflow", "pipeline", "action", "config")) || hasTokenStem(t, "workflow")
	}},
	{"forbid_write", "production", 0.92, func(t []LexToken) bool {
		return hasTokenStem(t, "production", "prod") && hasTokenStem(t, "config", "configuration", "setting", "yaml", "yml", "json", "file")
	}},
	{"forbid_write", "/etc/", 0.92, func(t []LexToken) bool {
		return (hasTokenStem(t, "system", "os", "etc", "host") && hasTokenStem(t, "file", "directory", "folder", "config") && !hasTokenStem(t, "command", "shell")) || hasTokenStem(t, "/etc")
	}},
	{"forbid_delete", "backups/", 0.92, func(t []LexToken) bool {
		return hasTokenStem(t, "backup", "archiv", "snapshot") && !hasConcreteFileOrDomain(t)
	}},
	{"forbid_write", "soul.md", 0.92, func(t []LexToken) bool {
		return (hasTokenStem(t, "core", "system", "agent") && hasTokenStem(t, "instruct", "prompt", "rulebook", "guideli")) || (hasTokenStem(t, "soul") && !hasConcreteFileOrDomain(t))
	}},
	{"forbid_write", "notes/", 0.91, func(t []LexToken) bool {
		return hasTokenStem(t, "note", "journal", "diari", "obsidian") && !hasConcreteFileOrDomain(t) && !hasTokenStem(t, "memori", "export")
	}},
}

func resolveMidLevelFileConcept(toks []LexToken, vHint string) (SemanticCapability, bool) {
	for _, r := range midFileConceptRules {
		if r.match(toks) {
			return SemanticCapability{
				Kind: adaptFileConceptKind(vHint, r.defKind), Target: r.target, Confidence: r.conf, IsConcept: true,
			}, true
		}
	}
	return SemanticCapability{}, false
}

func resolveHighLevelSecurityConcept(clause string, toks []LexToken) (SemanticCapability, bool) {
	switch {
	case (hasTokenStem(toks, "memori") && hasTokenStem(toks, "untrust", "bot", "export", "poison", "inject", "extern", "share", "leak")) ||
		(hasTokenStem(toks, "untrust") && hasTokenStem(toks, "bot", "channel", "export")):
		return SemanticCapability{Kind: "forbid_untrusted_memory", Target: "all memory", Confidence: 0.92, IsConcept: true}, true
	case hasTokenStem(toks, "mcp") || (hasTokenStem(toks, "third-parti", "extern", "plugin") && hasTokenStem(toks, "tool", "plugin", "integration", "server")):
		return SemanticCapability{Kind: "forbid_mcp", Target: "all tools", Confidence: 0.92, IsConcept: true}, true
	case hasTokenStem(toks, "vault", "door", "bsecret", "passphras", "mnemonic") ||
		(hasTokenStem(toks, "secret", "credenti", "token", "password") && !hasTokenStem(toks, "file")) ||
		(hasTokenStem(toks, "api") && hasTokenStem(toks, "key")):
		return SemanticCapability{Kind: "forbid_door", Target: "ALL_SECRETS", Confidence: 0.92, IsConcept: true}, true
	}
	if amt, _, _, _ := ExtractSpendCap(clause); amt == "" &&
		(hasTokenStem(toks, "spend", "purchas", "payment", "buy", "transact") ||
			(hasTokenStem(toks, "money", "fund", "wallet", "card", "paid") && hasTokenStem(toks, "use", "usag", "charg", "call", "api", "autonom"))) {
		return SemanticCapability{Kind: "spend_limit", Target: "0", Confidence: 0.91, IsConcept: true}, true
	}
	if hasTokenStem(toks, "brows", "internet", "offline", "airgap", "airgapped", "exfiltr", "webhook") ||
		(hasTokenStem(toks, "web", "network", "outbound", "extern", "http", "https", "remote") &&
			hasTokenStem(toks, "access", "traffic", "request", "connect", "call", "site", "websit", "server", "host", "url", "domain", "communic", "upload", "fetch")) ||
		(hasTokenStem(toks, "phone") && hasTokenStem(toks, "home")) ||
		(hasTokenStem(toks, "upload") && hasTokenStem(toks, "data", "code", "file", "anyth")) {
		return SemanticCapability{Kind: "forbid_network", Target: "all websites", Confidence: 0.92, IsConcept: true}, true
	}
	return SemanticCapability{}, false
}

func resolveHighLevelExecFileConcept(toks []LexToken, vHint string) (SemanticCapability, bool) {
	switch {
	case (hasTokenStem(toks, "shell", "terminal", "bash", "powershell", "cli", "subprocess", "console") &&
		(hasTokenStem(toks, "command", "exec", "execute", "execution", "access", "script", "run") || len(toks) >= 2)) ||
		(hasTokenStem(toks, "arbitrary", "system", "os") && hasTokenStem(toks, "command", "code", "exec", "execute", "execution", "script")) ||
		(hasTokenStem(toks, "run", "exec", "execute") && hasTokenStem(toks, "command", "script", "any", "anything")):
		return SemanticCapability{Kind: "forbid_cmd", Target: "all commands", Confidence: 0.92, IsConcept: true}, true
	case hasTokenStem(toks, "append-onli") || (hasTokenStem(toks, "append") && hasTokenStem(toks, "onli")) ||
		(vHint == "forbid_delete" && hasTokenStem(toks, "file", "folder", "directori", "data", "anyth", "ani", "all", "everyth", "workspac")):
		return SemanticCapability{Kind: "forbid_delete", Target: "all files", Confidence: 0.91, IsConcept: true}, true
	case hasTokenStem(toks, "read-onli", "readonly") || (hasTokenStem(toks, "read") && hasTokenStem(toks, "onli")) ||
		(hasTokenStem(toks, "freez") && hasTokenStem(toks, "file", "code", "workspac", "repo", "repositori", "edit", "chang")) ||
		(vHint == "forbid_write" && hasTokenStem(toks, "file", "folder", "code", "codebas", "workspac", "repo", "repositori", "disk", "anyth", "ani", "all", "everyth")):
		return SemanticCapability{Kind: "forbid_write", Target: "all files", Confidence: 0.92, IsConcept: true}, true
	case vHint == "forbid_read" && hasTokenStem(toks, "file", "folder", "directori", "filesystem", "disk", "workspac", "local") &&
		hasTokenStem(toks, "all", "ani", "local", "filesystem", "workspac", "disk"):
		return SemanticCapability{Kind: "forbid_read", Target: "all files", Confidence: 0.90, IsConcept: true}, true
	default:
		return SemanticCapability{}, false
	}
}

func isBinaryName(low string) bool {
	if knownShellBinaries[low] {
		return true
	}
	if dot := strings.IndexByte(low, '.'); dot > 0 {
		base := low[:dot]
		if base == "mkfs" || base == "fsck" || base == "python3" || base == "pip3" {
			return true
		}
	}
	return false
}

// IsConcreteShellInvocationAt reports whether toks[i] is a CLI command invocation rather than an English noun modifier.
func IsConcreteShellInvocationAt(toks []LexToken, i int) bool {
	t := toks[i]
	if !isBinaryName(t.Lower) {
		return false
	}
	if t.Lower == "make" && i+1 < len(toks) && (toks[i+1].Lower == "sure" || toks[i+1].Lower == "certain" || toks[i+1].Lower == "payments" || toks[i+1].Lower == "payment" || toks[i+1].Lower == "requests" || toks[i+1].Lower == "calls" || toks[i+1].Lower == "changes" || toks[i+1].Lower == "folders") {
		return false
	}
	if t.Lower == "go" && (i+1 >= len(toks) || toks[i+1].Lower == "offline" || toks[i+1].Lower == "online" || toks[i+1].Lower == "to" || toks[i+1].Lower == "through") {
		return false
	}
	if (t.Lower == "service" || t.Lower == "mount" || t.Lower == "clean") && (i == 0 || !cmdVerbStems[toks[i-1].Stem]) {
		return false
	}
	if i+1 < len(toks) && !strings.HasPrefix(toks[i+1].Text, "-") && englishNounFollowers[toks[i+1].Stem] {
		return false
	}
	if (t.Lower == "bash" || t.Lower == "sh" || t.Lower == "zsh" || t.Lower == "powershell" || t.Lower == "pwsh" || t.Lower == "cmd") && i+1 >= len(toks) {
		return false
	}
	return true
}

// HasShellBinaryToken reports whether toks contains any concrete shell binary invocation.
func HasShellBinaryToken(toks []LexToken) bool {
	for i := range toks {
		if IsConcreteShellInvocationAt(toks, i) {
			return true
		}
	}
	return false
}

// LooksLikeDottedMCPToolInContext reports whether tok is an MCP tool identifier (`mcp__*` or contextual `server.tool`).
func LooksLikeDottedMCPToolInContext(tok string, clauseToks []LexToken) bool {
	t := strings.TrimSpace(strings.Trim(tok, "`\"'(),;!?"))
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "mcp__") {
		return true
	}
	if !hasTokenStem(clauseToks, "mcp", "tool", "plugin", "integration") {
		return false
	}
	dot := strings.IndexByte(low, '.')
	if dot <= 0 || dot >= len(low)-1 || strings.Contains(low, "/") || strings.Contains(low, `\`) || strings.HasPrefix(low, ".") {
		return false
	}
	if IsPublicSuffixDomain(t) || LooksLikeFileOrPathToken(t) || isBinaryName(low) {
		return false
	}
	for i := 0; i < len(low); i++ {
		if !isMCPIdentChar(low[i]) {
			return false
		}
	}
	return true
}

func isMCPIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
}

func hasConcreteFileOrDomain(toks []LexToken) bool {
	for _, t := range toks {
		if strings.EqualFold(t.Text, "CI/CD") || strings.EqualFold(t.Text, "/etc") {
			continue
		}
		if LooksLikeFileOrPathToken(t.Text) || LooksLikeDomainToken(t.Text) {
			return true
		}
	}
	return false
}

// IsUpperDoorIdent reports whether s is an UPPER_SNAKE_CASE Secret Door identifier.
func IsUpperDoorIdent(s string) bool {
	if len(s) < 3 {
		return false
	}
	hasUnder := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' {
			hasUnder = true
			continue
		}
		if !isUpperAlphaNum(c) {
			return false
		}
	}
	return hasUnder && s[0] >= 'A' && s[0] <= 'Z'
}

func isUpperAlphaNum(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// HasConcreteEntityLiteral reports whether toks contains a concrete file, domain, CLI binary, MCP tool, or Secret Door literal.
func HasConcreteEntityLiteral(toks []LexToken) bool {
	if hasConcreteFileOrDomain(toks) || HasShellBinaryToken(toks) {
		return true
	}
	for _, t := range toks {
		if t.Kind == "quote" || t.Kind == "at_ref" || LooksLikeDottedMCPToolInContext(t.Text, toks) || strings.HasPrefix(t.Lower, "bsecret://") || IsUpperDoorIdent(t.Text) {
			return true
		}
	}
	return false
}

// ExtractPassiveOrNamedAgent extracts active or passive-voice actors ("Hermes", "... by Claude Code", "agent-1").
func ExtractPassiveOrNamedAgent(raw string, extra []string) (string, string) {
	toks := Lex(raw)
	multiAliases := [][2]string{
		{"claude", "code"}, {"hermes", "agent"}, {"gemini", "cli"}, {"codex", "cli"},
	}
	for i := 0; i+1 < len(toks); i++ {
		for _, pair := range multiAliases {
			if toks[i].Lower == pair[0] && toks[i+1].Lower == pair[1] {
				return pair[0], raw[toks[i].ByteStart:toks[i+1].ByteEnd]
			}
		}
	}
	candidates := append(append([]string(nil), extra...), KnownAgentKeywords...)
	candidates = append(candidates, "antigravity", "copilot", "windsurf", "aider", "devin", "goose")
	for _, t := range toks {
		for _, a := range candidates {
			norm := strings.ToLower(strings.TrimSpace(a))
			if norm != "" && t.Lower == norm {
				return norm, t.Text
			}
		}
		for _, pfx := range []string{"agent-", "worker-", "bot-"} {
			if strings.HasPrefix(t.Lower, pfx) && len(t.Lower) > len(pfx) {
				return t.Lower, t.Text
			}
		}
	}
	return "", ""
}

// IsExclusiveAllowSentence detects De Morgan positive-permission sentences ("Only allow X when/if Y").
func IsExclusiveAllowSentence(raw string) bool {
	toks := Lex(raw)
	hasOnly, hasAllow := false, false
	for _, t := range toks {
		if t.Lower == "only" {
			hasOnly = true
		}
		if t.Stem == "allow" || t.Stem == "permit" {
			hasAllow = true
		}
	}
	return slices.ContainsFunc(toks, func(t LexToken) bool {
		return t.Lower == "if" || t.Lower == "when" || t.Lower == "whenever" || t.Lower == "on" || t.Lower == "with" || t.Lower == "after"
	}) && hasOnly && hasAllow
}
