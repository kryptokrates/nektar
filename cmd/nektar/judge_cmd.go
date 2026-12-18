package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/receipt"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verdictstore"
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
	ledger := fs.String("ledger", "default", usage)
	fs.StringVar(ledger, "shard", "default", "Alias for -ledger")
	return ledger
}

func bindOutputFlag(fs *flag.FlagSet, usage string) *string {
	out := fs.String("o", "", usage)
	fs.StringVar(out, "out", "", "Alias for -o")
	return out
}

func cmdAssert(args []string) error {
	fs := flag.NewFlagSet("assert", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Law Book ledger/shard")
	tier := fs.Int("tier", 25, "CLKA clearance tier (0=prohibitions/public, 25=standard, 80=restricted)")
	domain := fs.String("domain", "default", "CLKA domain scope")
	annotation := fs.String("annotation", "", "Optional non-executable display annotation")
	ilangFile := fs.String("ilang", "", "Optional path to .ilang facts file (::FACT, ::STATE, ::DECIDE)")
	anchor := fs.Bool("anchor", false, "Anchor immediately on BSV NektarAnchor")
	dataDir := fs.String("data-dir", "", "Override data directory")
	var flagAtoms multiStringFlag
	fs.Var(&flagAtoms, "atom", "Ground Mangle atom (repeatable; positional args also accepted)")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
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
	atoms = append(atoms, fs.Args()...)
	if len(atoms) == 0 && strings.TrimSpace(ilangSrc) == "" {
		return errors.New("usage: nektar assert [-ledger <name>] [-atom '<ground_atom>'] ['<ground_atom>' ...] (or -ilang <file.ilang>)")
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:       *ledger,
		Tier:        *tier,
		Domain:      *domain,
		Atoms:       atoms,
		ILangSource: ilangSrc,
		Annotation:  *annotation,
		Anchor:      *anchor,
	})
	if err != nil {
		return err
	}
	return printPrettyJSON(res)
}

func cmdRule(args []string) error {
	fs := flag.NewFlagSet("rule", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Law Book ledger/shard")
	tier := fs.Int("tier", 25, "CLKA clearance tier for Horn clauses (0..100)")
	domain := fs.String("domain", "default", "CLKA domain scope")
	ilangFile := fs.String("ilang", "", "Optional path to .ilang rules/boundaries file (::RULE, ::BOUNDARY, ::EXCLUDE, [VERB:...])")
	anchor := fs.Bool("anchor", false, "Anchor immediately on BSV")
	dataDir := fs.String("data-dir", "", "Override data directory")
	var flagRules multiStringFlag
	fs.Var(&flagRules, "rule", "Mangle Horn clause (repeatable; positional args also accepted)")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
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
	rules = append(rules, fs.Args()...)
	if len(rules) == 0 && strings.TrimSpace(ilangSrc) == "" {
		return errors.New("usage: nektar rule [-ledger <name>] [-rule '<horn_clause>'] ['<horn_clause>' ...] (or -ilang <file.ilang>)")
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:       *ledger,
		Tier:        *tier,
		Domain:      *domain,
		Rules:       rules,
		ILangSource: ilangSrc,
		Anchor:      *anchor,
	})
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
	if err := fs.Parse(args); err != nil {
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
	rules := fs.Args()
	if len(rules) == 0 && strings.TrimSpace(ilangSrc) == "" {
		return errors.New("usage: nektar policy [flags] '<policy_rule>' [...] (or -ilang <file.ilang>)")
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	dag, err := rt.mem.CommitPolicy(ctx, judge.CommitPolicyInput{Name: *name, Rules: rules, ILangSource: ilangSrc, Merge: *merge})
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
	ledger := bindLedgerFlag(fs, "Target Law Book ledger/shard")
	principal := fs.String("principal", "", "Recipient compressed secp256k1 pubkey hex")
	minEp := fs.Uint64("min-epoch", 1, "Minimum GGM epoch bound (inclusive)")
	maxEp := fs.Uint64("max-epoch", 1, "Maximum GGM epoch bound (inclusive)")
	tiersStr := fs.String("tiers", "0,25", "Comma-separated allowed clearance tiers")
	domainsStr := fs.String("domains", "default", "Comma-separated allowed CLKA domains")
	setDomainsStr := fs.String("set-domains", "", "Optional comma-separated Parent>Child domain DAG edges to configure on ledger (e.g. finance>finance/eu)")
	counterpartyPub := fs.String("counterparty", "", "Optional 2-party ECDH counterparty compressed secp256k1 pubkey hex")
	outPath := bindOutputFlag(fs, "Optional output file path for signed KeyRing JSON (subcommands: keygen | import-sealed)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tiers, err := parseIntCSV(*tiersStr)
	if err != nil {
		return err
	}
	ctx := context.Background()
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
		fmt.Printf("wrote signed KeyRing (%s) to %s\n", kr.ClearanceRoot, *outPath)
		return nil
	}
	return printPrettyJSON(kr)
}

func cmdAdjudicate(args []string) error {
	fs := flag.NewFlagSet("adjudicate", flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Target Law Book ledger/shard")
	queryFlag := fs.String("query", "", "Formal ground query atom (positional '<query_atom>' also accepted)")
	prohib := fs.String("prohibition", "", "Optional formal prohibition query atom (emits DENIED proof if entailed)")
	keyringPath := fs.String("keyring", "", "Optional path to signed GGM KeyRing JSON file")
	credPath := fs.String("credential", "", "Optional self-custodied agent .cred.json (authenticates over BRC-104 with holder-bound KeyRing)")
	identityPath := fs.String("identity", "", "Optional override path to agent.identity.json when using -credential")
	serverURL := fs.String("server", "", "Judge server URL for BRC-104 -credential adjudication")
	atAnchor := fs.Int64("at-anchor", -1, "Optional historical anchor batch N (>=0) for deterministic time-travel replay")
	maxDisclosed := fs.Int("max-disclosed-tier", -1, "Optional maximum tier disclosed in plaintext; higher tiers embed CLKA SealedEnvelopes")
	anchorNow := fs.Bool("anchor", false, "Anchor transition PostStateRoot immediately on BSV NektarAnchor")
	outReceipt := bindOutputFlag(fs, "Optional output path for standalone offline .receipt.json AuditBundle")
	shareLink := fs.Bool("share-link", false, "Print a 1-click zero-upload browser Proof Card URL (https://nektar.run/verify#bundle=...)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	queryAtom := strings.TrimSpace(*queryFlag)
	if queryAtom == "" && fs.NArg() >= 1 {
		queryAtom = strings.TrimSpace(fs.Arg(0))
	}
	if queryAtom == "" {
		return errors.New("usage: nektar adjudicate [-ledger <name>] [-query '<query_atom>' | '<query_atom>'] [-o verdict.receipt.json]")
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
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	res, err := rt.mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                *ledger,
		QueryAtom:            queryAtom,
		ProhibitionQueryAtom: *prohib,
		KeyRing:              kr,
		AtAnchor:             anchorPtr,
		MaxDisclosedTier:     maxDiscPtr,
		Anchor:               *anchorNow,
	})
	if err != nil {
		return err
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
			fmt.Fprintf(os.Stderr, "Proof Card URL (100%% offline in browser, no account):\n%s\n", link)
		}
	}
	return printPrettyJSON(res)
}

func cmdAutomaton(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: nektar automaton <deploy|step|halt|get> [flags]")
		return nil
	}
	sub := args[0]
	fs := flag.NewFlagSet("automaton "+sub, flag.ContinueOnError)
	id := fs.String("id", "", "Automaton covenant ID")
	specFile := fs.String("file", "", "Path to JSON request payload (deploySpec or stepSpec)")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	switch sub {
	case "get":
		rec, err := rt.mem.GetAutomaton(*id)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	case "halt":
		rec, err := rt.mem.HaltAutomaton(ctx, *id)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	case "deploy":
		raw, err := readCLIInputFile(*specFile)
		if err != nil {
			return err
		}
		var in judge.DeployAutomatonInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return err
		}
		rec, err := rt.mem.DeployAutomaton(ctx, in)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	case "step":
		raw, err := readCLIInputFile(*specFile)
		if err != nil {
			return err
		}
		var in judge.StepAutomatonInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return err
		}
		rec, err := rt.mem.StepAutomatonWithVerdict(ctx, in)
		if err != nil {
			return err
		}
		return printPrettyJSON(rec)
	default:
		return fmt.Errorf("unknown automaton subcommand %q (expected deploy|step|halt|get)", sub)
	}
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
	ledger := bindLedgerFlag(fs, "Target Law Book ledger/shard")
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
	// Offline verify-zip requires ZERO SQLite and ZERO daemon!
	if sub == "verify-zip" || sub == "verify" {
		target := strings.TrimSpace(*zipPath)
		if target == "" && fs.NArg() > 0 {
			target = fs.Arg(0)
		}
		return runLedgerVerifyZip(target, *queryAtom, *expectedPub)
	}
	ctx := context.Background()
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

func cmdStore(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: nektar store <catalog|publish|order|fund|complete> [flags]")
		return nil
	}
	sub := args[0]
	fs := flag.NewFlagSet("store "+sub, flag.ContinueOnError)
	ledger := bindLedgerFlag(fs, "Law Book ledger to publish")
	title := fs.String("title", "", "Listing title")
	price := fs.Uint64("price", 1000, "Price in satoshis")
	listingID := fs.String("listing", "", "Listing ID")
	buyerPub := fs.String("buyer-pub", "", "Buyer compressed pubkey hex")
	orderID := fs.String("order", "", "Order ID")
	escrowBeef := fs.String("escrow-beef", "", "Hex AtomicBEEF of funded DisclosureSale escrow tx")
	escrowVout := fs.Uint("escrow-vout", 0, "Output index of DisclosureSale escrow UTXO")
	settlementRef := fs.String("txid", "", "64-hex BSV settlement txid (for locally funded escrow)")
	checkoutTok := fs.String("checkout-token", "", "Verified enterprise checkout token")
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, getNet(), *dataDir, "")
	if err != nil {
		return err
	}
	defer rt.closeFn()
	vs, err := verdictstore.New(rt.mem, verdictstore.Config{
		CheckoutHMACSecret: strings.TrimSpace(os.Getenv("NEKTAR_CHECKOUT_HMAC_SECRET")),
	})
	if err != nil {
		return err
	}
	switch sub {
	case "catalog":
		items, err := vs.ListCatalog()
		if err != nil {
			return err
		}
		return printPrettyJSON(items)
	case "publish":
		l, err := vs.PublishLawBook(ctx, verdictstore.PublishLawBookInput{
			Shard: *ledger, Title: *title, PriceSats: *price,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(l)
	case "order":
		o, err := vs.CreateOrder(ctx, verdictstore.CreateOrderInput{
			ListingID: *listingID, BuyerPubHex: *buyerPub,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(o)
	case "fund":
		o, err := vs.FundOrderEscrow(ctx, *orderID)
		if err != nil {
			return err
		}
		return printPrettyJSON(o)
	case "complete":
		u, err := vs.CompleteOrderAndUnlock(ctx, verdictstore.CompleteOrderInput{
			OrderID:       *orderID,
			EscrowBeefHex: *escrowBeef,
			EscrowVout:    uint32(*escrowVout), // #nosec G115
			SettlementRef: *settlementRef,
			CheckoutToken: *checkoutTok,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(map[string]any{"order": u.Order, "buyTxId": u.BuyTxID, "verified": u.Verified, "zipBytes": len(u.ZipBytes)})
	default:
		return fmt.Errorf("unknown store subcommand %q (expected catalog|publish|order|fund|complete)", sub)
	}
}
