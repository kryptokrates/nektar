package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func readCLIInputFile(path string) ([]byte, error) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return nil, errors.New("file path is required")
	}
	return os.ReadFile(clean) // #nosec G304,G703 -- explicit operator-supplied CLI input file path
}

func printPrettyJSON(v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}

func parseIntCSV(s string) ([]int, error) {
	if strings.TrimSpace(s) == "" {
		return []int{0, 25}, nil
	}
	var out []int
	for part := range strings.SplitSeq(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("invalid tier integer %q: %w", p, err)
		}
		out = append(out, n)
	}
	return out, nil
}

func parseStrCSV(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, ", ") }

func (m *multiStringFlag) Set(val string) error {
	if trimmed := strings.TrimSpace(val); trimmed != "" {
		*m = append(*m, trimmed)
	}
	return nil
}

func bindLedgerFlag(fs *flag.FlagSet, usage string) *string {
	space := fs.String("space", "default", usage)
	fs.StringVar(space, "ledger", "default", "Alias for -space")
	fs.StringVar(space, "shard", "default", "Alias for -space")
	return space
}

func bindOutputFlag(fs *flag.FlagSet, usage string) *string {
	out := fs.String("o", "", usage)
	fs.StringVar(out, "out", "", "Alias for -o")
	return out
}

func parseAccessZoneFlag(zone string, fallbackTier int) (int, error) {
	switch strings.ToLower(strings.TrimSpace(zone)) {
	case "":
		return fallbackTier, nil
	case "public", "0":
		return 0, nil
	case "working_memory", "working-memory", "working", "25":
		return 25, nil
	case "locked_vault", "locked-vault", "locked", "vault", "80":
		return 80, nil
	default:
		return 0, fmt.Errorf("invalid -zone %q (expected public, working_memory, or locked_vault)", zone)
	}
}

func parseAccessZonesCSV(raw string) ([]int, error) {
	parts := parseStrCSV(raw)
	if len(parts) == 0 {
		return nil, errors.New("at least one Access Zone is required (e.g. public,working_memory)")
	}
	out := make([]int, 0, len(parts))
	seen := make(map[int]bool, len(parts))
	for _, p := range parts {
		lvl, err := parseAccessZoneFlag(p, -1)
		if err != nil {
			return nil, err
		}
		if !seen[lvl] {
			seen[lvl] = true
			out = append(out, lvl)
		}
	}
	return out, nil
}

func cmdAssert(args []string) error {
	fs := flag.NewFlagSet("assert", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Space name (holds the Law Book rules)")
	tier := fs.Int("tier", 25, "Legacy alias for -zone")
	zone := fs.String("zone", "", "Access Zone: public | working_memory | locked_vault")
	domain := fs.String("domain", "default", "Topic (Domain) inside the Space")
	annotation := fs.String("annotation", "", "Optional non-executable display annotation")
	ilangFile := fs.String("ilang", "", "Optional path to .ilang facts file (::FACT, ::STATE, ::DECIDE)")
	anchor := fs.Bool("anchor", false, "Anchor immediately on BSV NektarAnchor")
	dataDir := fs.String("data-dir", "", "Override data directory")
	var flagAtoms multiStringFlag
	fs.Var(&flagAtoms, "atom", "Ground Mangle atom (repeatable; positional args also accepted)")
	getNet := registerNetworkFlags(fs, "")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	var ilangSrc string
	if strings.TrimSpace(*ilangFile) != "" {
		raw, err := readCLIInputFile(*ilangFile)
		if err != nil {
			return err
		}
		ilangSrc = string(raw)
	}
	atoms := append([]string(nil), flagAtoms...)
	atoms = append(atoms, pos...)
	if len(atoms) == 0 && strings.TrimSpace(ilangSrc) == "" {
		return errors.New("usage: nektar assert [-space <name>] [-zone public|working_memory|locked_vault] [-atom '<ground_atom>'] ['<ground_atom>' ...] (or -ilang <file.ilang>)")
	}
	effTier, zErr := parseAccessZoneFlag(*zone, *tier)
	if zErr != nil {
		return zErr
	}
	ctx := context.Background()
	in := judge.AssertFactInput{
		Shard:       *ledger,
		Tier:        effTier,
		Domain:      *domain,
		Atoms:       atoms,
		ILangSource: ilangSrc,
		Annotation:  *annotation,
		Anchor:      *anchor,
	}
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(*ledger)+"/facts", in)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.AssertFact(ctx, in)
	if err != nil {
		return err
	}
	return printPrettyJSON(res)
}

func cmdRule(args []string) error {
	fs := flag.NewFlagSet("rule", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Space name (holds the Law Book rules)")
	tier := fs.Int("tier", 25, "Legacy alias for -zone")
	zone := fs.String("zone", "", "Access Zone: public | working_memory | locked_vault")
	domain := fs.String("domain", "default", "Topic (Domain) inside the Space")
	ilangFile := fs.String("ilang", "", "Optional path to .ilang rules/boundaries file (::RULE, ::BOUNDARY, ::EXCLUDE, [VERB:...])")
	anchor := fs.Bool("anchor", false, "Anchor immediately on BSV")
	dataDir := fs.String("data-dir", "", "Override data directory")
	var flagRules multiStringFlag
	fs.Var(&flagRules, "rule", "Mangle Horn clause (repeatable; positional args also accepted)")
	getNet := registerNetworkFlags(fs, "")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	var ilangSrc string
	if strings.TrimSpace(*ilangFile) != "" {
		raw, err := readCLIInputFile(*ilangFile)
		if err != nil {
			return err
		}
		ilangSrc = string(raw)
	}
	rules := append([]string(nil), flagRules...)
	rules = append(rules, pos...)
	if len(rules) == 0 && strings.TrimSpace(ilangSrc) == "" {
		return errors.New("usage: nektar rule [-space <name>] [-zone public|working_memory|locked_vault] [-rule '<horn_clause>'] ['<horn_clause>' ...] (or -ilang <file.ilang>)")
	}
	effTier, zErr := parseAccessZoneFlag(*zone, *tier)
	if zErr != nil {
		return zErr
	}
	ctx := context.Background()
	in := judge.CommitRulesInput{
		Shard:       *ledger,
		Tier:        effTier,
		Domain:      *domain,
		Rules:       rules,
		ILangSource: ilangSrc,
		Anchor:      *anchor,
	}
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(*ledger)+"/rules", in)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.CommitRules(ctx, in)
	if err != nil {
		return err
	}
	return printPrettyJSON(res)
}

func cmdPolicy(args []string) error {
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	name := fs.String("name", "default", "PolicyDAG name")
	ilangFile := fs.String("ilang", "", "Optional path to .ilang policy/boundary file")
	merge := fs.Bool("merge", false, "Merge into active PolicyDAG instead of replacing")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	var ilangSrc string
	if strings.TrimSpace(*ilangFile) != "" {
		raw, err := readCLIInputFile(*ilangFile)
		if err != nil {
			return err
		}
		ilangSrc = string(raw)
	}
	rules := pos
	if len(rules) == 0 && strings.TrimSpace(ilangSrc) == "" {
		return errors.New("usage: nektar policy [flags] '<policy_rule>' [...] (or -ilang <file.ilang>)")
	}
	ctx := context.Background()
	in := judge.CommitPolicyInput{Name: *name, Rules: rules, ILangSource: ilangSrc, Merge: *merge}
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/policies/dag", in)
		if err != nil {
			return err
		}
		return printPrettyJSON(out)
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	dag, err := rt.mem.CommitPolicy(ctx, in)
	if err != nil {
		return err
	}
	return printPrettyJSON(map[string]any{
		"ok":         true,
		"policyRoot": dag.RootHex(),
		"ruleCount":  len(dag.Rules()),
		"rules":      dag.Rules(),
	})
}

func cmdClearance(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "keygen":
			return cmdClearanceKeygen(args[1:])
		case "import-sealed":
			return cmdClearanceImportSealed(args[1:])
		}
	}
	fs := flag.NewFlagSet("clearance", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Space name (holds the Law Book rules)")
	principal := fs.String("principal", "", "Recipient compressed secp256k1 pubkey hex")
	minEp := fs.Uint64("min-epoch", 1, "Minimum GGM epoch bound (inclusive)")
	maxEp := fs.Uint64("max-epoch", 1, "Maximum GGM epoch bound (inclusive)")
	zonesStr := fs.String("zones", "public,working_memory", "Comma-separated allowed Access Zones (public,working_memory)")
	tiersStr := fs.String("tiers", "", "Legacy numeric alias for -zones")
	domainsStr := fs.String("domains", "default", "Comma-separated allowed topics (Domains)")
	setDomainsStr := fs.String("set-domains", "", "Optional comma-separated Parent>Child topic DAG edges to configure on Space Law Book (e.g. finance>finance/eu)")
	counterpartyPub := fs.String("counterparty", "", "Optional 2-party ECDH counterparty compressed secp256k1 pubkey hex")
	outPath := bindOutputFlag(fs, "Optional output file path for signed Handoff Key JSON (subcommands: keygen | import-sealed)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var (
		tiers []int
		err   error
	)
	if strings.TrimSpace(*tiersStr) != "" {
		tiers, err = parseIntCSV(*tiersStr)
	} else {
		tiers, err = parseAccessZonesCSV(*zonesStr)
	}
	if err != nil {
		return err
	}
	ctx := context.Background()
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return issueClearanceViaLiveDaemon(ctx, info, liveClearanceParams{
			ledger:          *ledger,
			principal:       *principal,
			setDomainsStr:   *setDomainsStr,
			counterpartyPub: *counterpartyPub,
			domainsStr:      *domainsStr,
			outPath:         *outPath,
			minEp:           *minEp,
			maxEp:           *maxEp,
			tiers:           tiers,
		})
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	if strings.TrimSpace(*setDomainsStr) != "" {
		var edges []lattice.DomainEdge
		for _, spec := range parseStrCSV(*setDomainsStr) {
			p, c, ok := strings.Cut(spec, ">")
			if !ok || strings.TrimSpace(p) == "" || strings.TrimSpace(c) == "" {
				return fmt.Errorf("invalid domain edge %q (expected Parent>Child)", spec)
			}
			edges = append(edges, lattice.DomainEdge{Parent: strings.TrimSpace(p), Child: strings.TrimSpace(c)})
		}
		if err := rt.mem.SetDomainHierarchy(*ledger, edges); err != nil {
			return err
		}
	}
	if strings.TrimSpace(*counterpartyPub) != "" {
		if err := rt.mem.SetCounterpartyPub(*ledger, *counterpartyPub); err != nil {
			return err
		}
	}
	kr, err := rt.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: *principal,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:           *ledger,
			MinEpoch:        *minEp,
			MaxEpoch:        *maxEp,
			AllowedTiers:    tiers,
			AllowedDomains:  parseStrCSV(*domainsStr),
			CounterpartyPub: strings.TrimSpace(*counterpartyPub),
		}},
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(*outPath) != "" {
		raw, mErr := json.MarshalIndent(kr, "", "  ")
		if mErr != nil {
			return mErr
		}
		if wErr := os.WriteFile(*outPath, raw, 0o600); wErr != nil {
			return wErr
		}
		fmt.Printf("wrote signed Handoff Key (%s) to %s\n", kr.ClearanceRoot, *outPath)
		return nil
	}
	return printPrettyJSON(kr)
}

func cmdAdjudicate(args []string) error {
	fs := flag.NewFlagSet("adjudicate", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Space name (holds the Law Book rules)")
	queryFlag := fs.String("query", "", "Formal ground query atom (positional '<query_atom>' also accepted)")
	prohib := fs.String("prohibition", "", "Optional formal prohibition query atom (emits DENIED proof if entailed)")
	keyringPath := fs.String("keyring", "", "Optional path to signed Handoff Key JSON file")
	credPath := fs.String("credential", "", "Optional self-custodied agent .cred.json (authenticates over BRC-104 with holder-bound KeyRing)")
	identityPath := fs.String("identity", "", "Optional override path to agent.identity.json when using -credential")
	serverURL := fs.String("server", "", "Judge server URL for BRC-104 -credential adjudication")
	atAnchor := fs.Int64("at-anchor", -1, "Optional historical anchor batch N (>=0) for deterministic time-travel replay")
	maxDisclosed := fs.Int("max-disclosed-tier", -1, "Optional maximum tier disclosed in plaintext; higher tiers embed CLKA SealedEnvelopes")
	anchorNow := fs.Bool("anchor", false, "Anchor transition PostStateRoot immediately on BSV NektarAnchor")
	outReceipt := bindOutputFlag(fs, "Optional output path for standalone offline .receipt.json AuditBundle")
	shareLink := fs.Bool("share-link", false, "Print a compact offline #bundle= proof fragment (for nektar-memory adopt)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	queryAtom := strings.TrimSpace(*queryFlag)
	if queryAtom == "" && len(pos) >= 1 {
		queryAtom = strings.TrimSpace(pos[0])
	}
	if queryAtom == "" {
		return errors.New("usage: nektar adjudicate [-space <name>] [-query '<query_atom>' | '<query_atom>'] [-o verdict.receipt.json]")
	}
	var anchorPtr *int64
	if *atAnchor >= 0 {
		v := *atAnchor
		anchorPtr = &v
	}
	var maxDiscPtr *int
	if *maxDisclosed >= 0 {
		v := *maxDisclosed
		maxDiscPtr = &v
	}
	ctx := context.Background()
	if strings.TrimSpace(*credPath) != "" {
		return runRemoteAdjudicateWithCredential(ctx, remoteAdjudicateOpts{
			CredPath:         *credPath,
			IdentityOverride: *identityPath,
			ServerOverride:   *serverURL,
			Ledger:           *ledger,
			QueryAtom:        queryAtom,
			Prohibition:      *prohib,
			AtAnchor:         anchorPtr,
			MaxDisclosed:     maxDiscPtr,
			OutReceipt:       *outReceipt,
		})
	}
	var kr *lattice.KeyRing
	if strings.TrimSpace(*keyringPath) != "" {
		raw, err := os.ReadFile(*keyringPath)
		if err != nil {
			return err
		}
		var loaded lattice.KeyRing
		if err := json.Unmarshal(raw, &loaded); err != nil {
			return fmt.Errorf("decode keyring %s: %w", *keyringPath, err)
		}
		kr = &loaded
	}
	adjIn := judge.AdjudicateInput{
		Shard:                *ledger,
		QueryAtom:            queryAtom,
		ProhibitionQueryAtom: *prohib,
		KeyRing:              kr,
		AtAnchor:             anchorPtr,
		MaxDisclosedTier:     maxDiscPtr,
		Anchor:               *anchorNow,
	}
	var res *judge.AdjudicateResult
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		var live judge.AdjudicateResult
		if err := callLiveAPIInto(ctx, info, http.MethodPost, "/v1/adjudicate", adjIn, &live); err != nil {
			return err
		}
		res = &live
	} else {
		rt, err := openRuntime(ctx, getNet(), *dataDir, "")
		if err != nil {
			return err
		}
		defer rt.closeFn()
		res, err = rt.mem.Adjudicate(ctx, adjIn)
		if err != nil {
			return err
		}
	}
	var bundleRaw []byte
	if res.Bundle != nil && (strings.TrimSpace(*outReceipt) != "" || *shareLink) {
		var mErr error
		bundleRaw, mErr = json.MarshalIndent(res.Bundle, "", "  ")
		if mErr != nil {
			return mErr
		}
		if strings.TrimSpace(*outReceipt) != "" {
			if wErr := os.WriteFile(*outReceipt, bundleRaw, 0o600); wErr != nil {
				return wErr
			}
		}
	}
	if *shareLink && len(bundleRaw) > 0 {
		if link, lErr := receipt.EncodeProofCardBundleURL("", bundleRaw); lErr == nil {
			fmt.Fprintf(os.Stderr, "Offline Proof Fragment (adoptable via nektar-memory adopt):\n%s\n", link)
		}
	}
	return printPrettyJSON(res)
}

func runLedgerVerifyZip(target, queryAtom, expectedPub string) error {
	raw, err := readCLIInputFile(target)
	if err != nil {
		return err
	}
	if strings.TrimSpace(queryAtom) != "" {
		rep, err := verifycore.ReplayQueryAgainstLawBookZip(raw, queryAtom, expectedPub)
		if err != nil {
			return err
		}
		return printPrettyJSON(rep)
	}
	ver, err := verifycore.VerifyLawBookZip(raw, expectedPub)
	if err != nil {
		return err
	}
	return printPrettyJSON(ver)
}

func cmdLedger(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: nektar ledger <list|state|transitions|instance|export|export-zip|verify-zip|rotate-epoch|anchor> [flags]")
		return nil
	}
	sub := args[0]
	fs := flag.NewFlagSet("ledger "+sub, flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Space name (holds the Law Book rules)")
	predsStr := fs.String("predicates", "", "Optional comma-separated predicate filter for ledger instance")
	outPath := bindOutputFlag(fs, "Output path for export/export-zip or instance")
	zipPath := fs.String("zip", "", "Path to signed .zip Law Book for offline verify-zip")
	queryAtom := fs.String("query", "", "Optional query atom for offline verify-zip replay")
	expectedPub := fs.String("issuer-pub", "", "Optional expected issuer compressed pubkey hex")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch sub {
	case "show":
		sub = "state"
	case "log":
		sub = "transitions"
	}
	// Offline verify-zip requires ZERO SQLite and ZERO daemon!
	if sub == "verify-zip" || sub == "verify" {
		target := strings.TrimSpace(*zipPath)
		if target == "" && fs.NArg() > 0 {
			target = fs.Arg(0)
		}
		return runLedgerVerifyZip(target, *queryAtom, *expectedPub)
	}
	switch sub {
	case "list", "state", "transitions", "instance", "export", "export-zip", "rotate-epoch", "anchor":
	default:
		return fmt.Errorf("unknown ledger subcommand %q (expected list|state|show|transitions|log|instance|export|verify|rotate-epoch|anchor)", args[0])
	}
	if (*ledger == "" || *ledger == "default") && fs.NArg() > 0 && sub != "list" {
		if pos := strings.TrimSpace(fs.Arg(0)); pos != "" && !strings.HasPrefix(pos, "-") {
			*ledger = pos
		}
	}
	ctx := context.Background()
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		if handled, lErr := tryRunLiveLedgerSubcommand(ctx, info, sub, *ledger, *predsStr, *outPath); handled {
			return lErr
		}
	}
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	switch sub {
	case "list":
		shards, err := rt.mem.ListUserShards()
		if err != nil {
			return err
		}
		return printPrettyJSON(map[string]any{"ok": true, "count": len(shards), "lawbooks": shards, "shards": shards})
	case "state":
		st, err := rt.mem.GetLawBookState(*ledger)
		if err != nil {
			return err
		}
		return printPrettyJSON(st)
	case "transitions":
		trs, err := rt.mem.ListAdjudicationTransitions(*ledger)
		if err != nil {
			return err
		}
		return printPrettyJSON(trs)
	case "rotate-epoch":
		ep, err := rt.mem.RotateLatticeEpoch(*ledger)
		if err != nil {
			return err
		}
		return printPrettyJSON(map[string]any{"ledger": *ledger, "epoch": ep})
	case "anchor":
		b, err := rt.mem.AnchorShard(ctx, *ledger)
		if err != nil {
			return err
		}
		return printPrettyJSON(b)
	case "instance":
		dag, err := rt.mem.InstanceDAGWithOptions(ctx, *ledger, judge.InstanceDAGOptions{
			Predicates: parseStrCSV(*predsStr),
		}, policy.Principal{})
		if err != nil {
			return err
		}
		if dest := strings.TrimSpace(*outPath); dest != "" {
			raw, mErr := json.MarshalIndent(dag, "", "  ")
			if mErr != nil {
				return mErr
			}
			if wErr := os.WriteFile(filepath.Clean(dest), raw, 0o600); wErr != nil { // #nosec G304,G703 -- explicit operator CLI output path
				return wErr
			}
		}
		return printPrettyJSON(dag)
	case "export", "export-zip":
		zipBytes, man, err := rt.mem.ExportLawBookZip(ctx, *ledger, nil)
		if err != nil {
			return err
		}
		dest := strings.TrimSpace(*outPath)
		if dest == "" {
			dest = fmt.Sprintf("nektar-lawbook-%s.zip", man.Shard)
		}
		if err := os.WriteFile(filepath.Clean(dest), zipBytes, 0o600); err != nil { // #nosec G304,G703 -- explicit operator CLI output path
			return err
		}
		return printPrettyJSON(map[string]any{"file": dest, "bytes": len(zipBytes), "manifest": man})
	default:
		return fmt.Errorf("unknown ledger subcommand %q", sub)
	}
}

type liveClearanceParams struct {
	ledger          string
	principal       string
	setDomainsStr   string
	counterpartyPub string
	domainsStr      string
	outPath         string
	minEp           uint64
	maxEp           uint64
	tiers           []int
}

func issueClearanceViaLiveDaemon(ctx context.Context, info *server.DaemonInfo, p liveClearanceParams) error {
	if strings.TrimSpace(p.setDomainsStr) != "" {
		var edges []lattice.DomainEdge
		for _, spec := range parseStrCSV(p.setDomainsStr) {
			parent, child, okE := strings.Cut(spec, ">")
			if !okE || strings.TrimSpace(parent) == "" || strings.TrimSpace(child) == "" {
				return fmt.Errorf("invalid domain edge %q (expected Parent>Child)", spec)
			}
			edges = append(edges, lattice.DomainEdge{Parent: strings.TrimSpace(parent), Child: strings.TrimSpace(child)})
		}
		if _, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(p.ledger)+"/domains", map[string]any{"edges": edges}); err != nil {
			return err
		}
	}
	if strings.TrimSpace(p.counterpartyPub) != "" {
		if _, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/lawbook/"+url.PathEscape(p.ledger)+"/counterparty", map[string]any{"counterpartyPubHex": strings.TrimSpace(p.counterpartyPub)}); err != nil {
			return err
		}
	}
	krReq := lattice.KeyRingRequest{
		PrincipalPubHex: p.principal,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:           p.ledger,
			MinEpoch:        p.minEp,
			MaxEpoch:        p.maxEp,
			AllowedTiers:    p.tiers,
			AllowedDomains:  parseStrCSV(p.domainsStr),
			CounterpartyPub: strings.TrimSpace(p.counterpartyPub),
		}},
	}
	out, err := callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/clearances", krReq)
	if err != nil {
		return err
	}
	if strings.TrimSpace(p.outPath) != "" {
		raw, mErr := json.MarshalIndent(out, "", "  ")
		if mErr != nil {
			return mErr
		}
		if wErr := os.WriteFile(filepath.Clean(p.outPath), raw, 0o600); wErr != nil { //nolint:gosec // explicit operator CLI output path
			return wErr
		}
		fmt.Printf("wrote signed Handoff Key to %s\n", p.outPath)
		return nil
	}
	return printPrettyJSON(out)
}
