package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
)

// --- 3 Memory-First Rules MCP Tools (default "judge" profile) ---
type MCPAssertFactEntry struct {
	Zone        string                        `json:"zone,omitempty" jsonschema:"Access Zone: public | working_memory | locked_vault"`
	Tier        int                           `json:"tier,omitempty" jsonschema:"Access Zone (0=Public / base bans, 25=Working Memory, 80=Locked Vault)"`
	Domain      string                        `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: general)"`
	Path        string                        `json:"path,omitempty" jsonschema:"Optional logical Git path"`
	Atoms       []string                      `json:"atoms,omitempty" jsonschema:"Strict ground Mangle Datalog atoms"`
	Assertions  []protocol.CanonicalAssertion `json:"assertions,omitempty" jsonschema:"Typed CanonicalAssertions"`
	ILangSource string                        `json:"ilangSource,omitempty" jsonschema:"Optional canonical iLang v5.0 source"`
	Annotation  string                        `json:"annotation,omitempty" jsonschema:"Non-executable human display note"`
	Refines     []core.RefinementEdge         `json:"refines,omitempty" jsonschema:"Optional acyclic AORG refinement edges"`
	CodePins    []core.CodePinRef             `json:"codePins,omitempty" jsonschema:"Optional AST-pinned source code commitments"`
}
type MCPAssertFactInput struct {
	Space       string                        `json:"space,omitempty" jsonschema:"Target Space name (holds the Rules; default: default)"`
	Ledger      string                        `json:"ledger,omitempty" jsonschema:"Alias for space"`
	Shard       string                        `json:"shard,omitempty" jsonschema:"Alias for space"`
	Zone        string                        `json:"zone,omitempty" jsonschema:"Access Zone: public | working_memory | locked_vault"`
	Tier        int                           `json:"tier,omitempty" jsonschema:"Access Zone (0=Public / base bans, 25=Working Memory, 80=Locked Vault)"`
	Domain      string                        `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: general)"`
	Path        string                        `json:"path,omitempty" jsonschema:"Optional logical Git path for computeDelta/invertDelta history"`
	Atoms       []string                      `json:"atoms,omitempty" jsonschema:"PRIMARY: strict ground Mangle Datalog atoms, e.g. [\"allergy(\\\"maya\\\", \\\"penicillin\\\")\", \"med_request(\\\"maya\\\", \\\"ibuprofen\\\", 400)\"] (raw prose rejected)"`
	Assertions  []protocol.CanonicalAssertion `json:"assertions,omitempty" jsonschema:"Typed CanonicalAssertions validated against predicate_schema/3"`
	ILangSource string                        `json:"ilangSource,omitempty" jsonschema:"Advanced/optional: strict iLang v5.0 ::FACT blocks; prefer atoms[] or entries[] for domain facts"`
	Annotation  string                        `json:"annotation,omitempty" jsonschema:"Non-executable human display note (never fed to Mangle)"`
	Refines     []core.RefinementEdge         `json:"refines,omitempty" jsonschema:"Optional acyclic AORG refinement/premise edges"`
	CodePins    []core.CodePinRef             `json:"codePins,omitempty" jsonschema:"Optional AST-pinned source code commitments"`
	Entries     []MCPAssertFactEntry          `json:"entries,omitempty" jsonschema:"Optional multi-tier batch of fact groups committed in a single call"`
	Anchor      bool                          `json:"anchor,omitempty" jsonschema:"Anchor immediately on BSV NektarAnchor"`
}
type MCPCommitRuleEntry struct {
	Kind        string                    `json:"kind,omitempty" jsonschema:"rules (default) | policy"`
	Zone        string                    `json:"zone,omitempty" jsonschema:"Access Zone: public | working_memory | locked_vault"`
	Tier        int                       `json:"tier,omitempty" jsonschema:"CLKA clearance tier (0..100)"`
	Domain      string                    `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: general)"`
	Path        string                    `json:"path,omitempty" jsonschema:"Optional logical Git path"`
	Name        string                    `json:"name,omitempty" jsonschema:"Optional PolicyDAG name when kind=policy"`
	Rules       []string                  `json:"rules,omitempty" jsonschema:"Stratified Mangle Horn clauses or PolicyDAG permit/forbid rules"`
	Axioms      []reasoning.OntologyAxiom `json:"axioms,omitempty" jsonschema:"Optional DL-Lite ontology axioms"`
	ILangSource string                    `json:"ilangSource,omitempty" jsonschema:"Optional canonical iLang v5.0 rules/boundaries"`
	Merge       bool                      `json:"merge,omitempty" jsonschema:"When kind=policy, merge into active PolicyDAG"`
	Refines     []core.RefinementEdge     `json:"refines,omitempty" jsonschema:"Optional acyclic AORG refinement edges"`
	CodePins    []core.CodePinRef         `json:"codePins,omitempty" jsonschema:"Optional AST-pinned source code commitments"`
}
type MCPCommitRuleInput struct {
	Space       string                    `json:"space,omitempty" jsonschema:"Target Space name (holds the Rules; default: default)"`
	Ledger      string                    `json:"ledger,omitempty" jsonschema:"Alias for space"`
	Shard       string                    `json:"shard,omitempty" jsonschema:"Alias for space"`
	Kind        string                    `json:"kind,omitempty" jsonschema:"rules (default: tier-sealed Horn clauses) | policy (v2 PolicyDAG)"`
	Zone        string                    `json:"zone,omitempty" jsonschema:"Access Zone: public | working_memory | locked_vault"`
	Tier        int                       `json:"tier,omitempty" jsonschema:"CLKA clearance tier for Horn clauses (0..100)"`
	Domain      string                    `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: general)"`
	Path        string                    `json:"path,omitempty" jsonschema:"Optional logical Git path"`
	Name        string                    `json:"name,omitempty" jsonschema:"Optional PolicyDAG name when kind=policy"`
	Rules       []string                  `json:"rules,omitempty" jsonschema:"PRIMARY: stratified Mangle Horn clauses using :le/:lt/:ge/:gt, !=, and !negation, e.g. [\"allow_med(P, M, D) :- med_request(P, M, D), :le(D, 500), !allergy(P, \\\"penicillin\\\").\"]"`
	Axioms      []reasoning.OntologyAxiom `json:"axioms,omitempty" jsonschema:"Optional DL-Lite ontology axioms compiled deterministically into Horn clauses"`
	ILangSource string                    `json:"ilangSource,omitempty" jsonschema:"Advanced/optional: iLang v5.0 ::BOUNDARY/::EXCLUDE safety locks only; prefer rules[] or entries[] for general domain rules"`
	Merge       bool                      `json:"merge,omitempty" jsonschema:"When kind=policy, merge into active PolicyDAG instead of replacing"`
	Refines     []core.RefinementEdge     `json:"refines,omitempty" jsonschema:"Optional acyclic AORG refinement edges"`
	CodePins    []core.CodePinRef         `json:"codePins,omitempty" jsonschema:"Optional AST-pinned source code commitments"`
	Entries     []MCPCommitRuleEntry      `json:"entries,omitempty" jsonschema:"Optional multi-tier batch of rule groups committed in a single call"`
	Anchor      bool                      `json:"anchor,omitempty" jsonschema:"Anchor immediately on BSV"`
}
type MCPAdjudicateQuery struct {
	QueryAtom             string                   `json:"queryAtom" jsonschema:"Strict ground Mangle query atom to prove or refute"`
	ProhibitionQueryAtom  string                   `json:"prohibitionQueryAtom,omitempty" jsonschema:"Optional formal prohibition query atom producing DENIED proof"`
	QueryFacts            []string                 `json:"queryFacts,omitempty" jsonschema:"Optional ephemeral caller-supplied ground facts (strictly input_*/req_*/case_* predicates) evaluated alongside the Rules without mutating them"`
	PolicyAction          string                   `json:"policyAction,omitempty" jsonschema:"Optional PolicyDAG action"`
	PolicyResource        *policy.Resource         `json:"policyResource,omitempty" jsonschema:"Optional PolicyDAG resource"`
	ContextAttrs          map[string]string        `json:"contextAttrs,omitempty" jsonschema:"Optional per-query PolicyDAG context attributes"`
	ILangJudgeBlock       string                   `json:"ilangJudgeBlock,omitempty" jsonschema:"Optional 4-line ::JUDGE{v5.0} block"`
	ILangVectorBPS        map[string]int64         `json:"ilangVectorBps,omitempty" jsonschema:"Optional 11-dim iLang v5.0 vector in integer basis points"`
	PresentationPlan      *render.PresentationPlan `json:"presentationPlan,omitempty" jsonschema:"Optional untrusted LLM PresentationPlan"`
	CausalParentDecisions []string                 `json:"causalParentDecisions,omitempty" jsonschema:"Optional 64-hex §16 parent decision hashes"`
}

type MCPAdjudicateInput struct {
	Space                 string                   `json:"space,omitempty" jsonschema:"Target Space name (holds the Rules; default: default)"`
	Ledger                string                   `json:"ledger,omitempty" jsonschema:"Alias for space"`
	Shard                 string                   `json:"shard,omitempty" jsonschema:"Alias for space"`
	HubURL                string                   `json:"hubUrl,omitempty" jsonschema:"External paid Rules mode: Hub URL hosting the provider's signed Capability Manifest"`
	OfferID               string                   `json:"offerId,omitempty" jsonschema:"External paid Rules mode: Offer ID discovered on hubUrl; pays via BRC-105 HTTP 402 and verifies AuditBundle + RulesRoot offline"`
	MaxPriceSats          uint64                   `json:"maxPriceSats,omitempty" jsonschema:"External paid Rules mode: buyer maximum satoshis willing to pay per check (default: 100)"`
	QueryAtom             string                   `json:"queryAtom,omitempty" jsonschema:"Strict ground Mangle query atom to prove or refute (omit when using queries[])"`
	ProhibitionQueryAtom  string                   `json:"prohibitionQueryAtom,omitempty" jsonschema:"Optional formal prohibition query atom producing DENIED proof"`
	QueryFacts            []string                 `json:"queryFacts,omitempty" jsonschema:"Optional ephemeral caller-supplied ground facts (strictly input_*/req_*/case_* predicates) evaluated without persisting them"`
	Queries               []MCPAdjudicateQuery     `json:"queries,omitempty" jsonschema:"Optional batch of ground queries evaluated in a single call against one shared Rules snapshot (or paid external Hub offer)"`
	KeyRing               map[string]any           `json:"keyRing,omitempty" jsonschema:"Optional signed GGM KeyRing JSON object bounding decryption mathematically"`
	MaxZone               string                   `json:"maxZone,omitempty" jsonschema:"Optional Access Zone ceiling: public | working_memory | locked_vault"`
	MaxTier               *int                     `json:"maxTier,omitempty" jsonschema:"Optional operator-only CLKA tier ceiling (e.g. 25 excludes Tier 80 secrets via a real GGM KeyRing); rejected for delegated agents"`
	AtAnchor              *int64                   `json:"atAnchor,omitempty" jsonschema:"Optional historical anchor batch N for deterministic time-travel replay"`
	PolicyPrincipal       *policy.Principal        `json:"policyPrincipal,omitempty" jsonschema:"Optional PolicyDAG principal"`
	PolicyAction          string                   `json:"policyAction,omitempty" jsonschema:"Optional PolicyDAG action"`
	PolicyResource        *policy.Resource         `json:"policyResource,omitempty" jsonschema:"Optional PolicyDAG resource"`
	ContextAttrs          map[string]string        `json:"contextAttrs,omitempty" jsonschema:"Optional PolicyDAG context attributes"`
	ILangJudgeBlock       string                   `json:"ilangJudgeBlock,omitempty" jsonschema:"Optional 4-line ::JUDGE{v5.0} block recomputed server-side via zero-float EvalFV5Fixed"`
	ILangVectorBPS        map[string]int64         `json:"ilangVectorBps,omitempty" jsonschema:"Optional 11-dim iLang v5.0 vector in integer basis points (0..10000)"`
	PresentationPlan      *render.PresentationPlan `json:"presentationPlan,omitempty" jsonschema:"Optional untrusted LLM PresentationPlan compiled safely via internal/render"`
	Delegations           []reasoning.Delegation   `json:"delegations,omitempty" jsonschema:"Optional §16 multi-agent signed Delegation records"`
	CausalParentDecisions []string                 `json:"causalParentDecisions,omitempty" jsonschema:"Optional 64-hex §16 parent decision/transition hashes"`
	ConsensusTimeMS       int64                    `json:"consensusTimeMs,omitempty" jsonschema:"Optional consensus timestamp in unix ms"`
	MaxDisclosedTier      *int                     `json:"maxDisclosedTier,omitempty" jsonschema:"Optional disclosure tier ceiling; higher-tier citations embed CLKA SealedEnvelopes"`
	IncludeBundle         bool                     `json:"includeBundle,omitempty" jsonschema:"Expert single-query only (~50 KB raw AuditBundle JSON); omit for normal checks — official receiptToken and verifyUrl are ALWAYS returned inline by default"`
}

type MCPLedgerInput struct {
	Action             string                    `json:"action" jsonschema:"list|status|schema|state|transitions|anchor|export_zip|instance_dag|issue_keyring|rotate_epoch|set_domains|get_domains|set_counterparty|publish_offer|discover_offers|offer_manifest|revoke_offer|deploy_rulebook|list_mounts|ask_mounted_oracle"`
	Space              string                    `json:"space,omitempty" jsonschema:"Target Space name (holds the Rules; default: default)"`
	Ledger             string                    `json:"ledger,omitempty" jsonschema:"Alias for space"`
	Shard              string                    `json:"shard,omitempty" jsonschema:"Alias for space"`
	MaxTier            *int                      `json:"maxTier,omitempty" jsonschema:"Optional CLKA clearance ceiling for action=schema or action=state (e.g. 25 hides Tier 80)"`
	IncludeRules       bool                      `json:"includeRules,omitempty" jsonschema:"For action=state: include tier-bounded predicates, requiredInputs, and visible rules inline"`
	HubURL             string                    `json:"hubUrl,omitempty" jsonschema:"Hub base URL for publish_offer, discover_offers, offer_manifest, revoke_offer, or deploy_rulebook"`
	OfferID            string                    `json:"offerId,omitempty" jsonschema:"Offer identifier for publish_offer, offer_manifest, revoke_offer, or deploy_rulebook"`
	Title              string                    `json:"title,omitempty" jsonschema:"Human-readable offer title for publish_offer or deploy_rulebook"`
	Summary            string                    `json:"summary,omitempty" jsonschema:"Short description of what the pay-per-use Rules validate (publish_offer or deploy_rulebook)"`
	Category           string                    `json:"category,omitempty" jsonschema:"Optional offer category (publish_offer or deploy_rulebook)"`
	AdjudicateURL      string                    `json:"adjudicateUrl,omitempty" jsonschema:"Optional public POST /v1/adjudicate URL (omit or set tunnel=true to auto-relay via Hub outbound reverse-tunnel)"`
	Tunnel             bool                      `json:"tunnel,omitempty" jsonschema:"Enable NAT-traversal outbound SSE reverse-tunnel via hubUrl (no public HTTPS server needed)"`
	MaxPublicTier      *int                      `json:"maxPublicTier,omitempty" jsonschema:"Highest Access Zone reachable by external paid callers (default: 0 Public; 25 Working Memory; Locked Vault >= 80 rejected)"`
	VerdictPriceSats   uint64                    `json:"verdictPriceSats,omitempty" jsonschema:"Satoshis charged per BRC-105 paid verdict (publish_offer or deploy_rulebook)"`
	ABoxMode           string                    `json:"aboxMode,omitempty" jsonschema:"pinned | anchored_tip (default: anchored_tip) for publish_offer or deploy_rulebook"`
	TTLSeconds         int64                     `json:"ttlSeconds,omitempty" jsonschema:"Optional offer validity window in seconds (publish_offer or deploy_rulebook)"`
	ExpectedOutcomes   []hub.ExpectedVerdictSpec `json:"expectedOutcomes,omitempty" jsonschema:"Optional documented example queries and expected verdicts in the signed Capability Manifest"`
	Lang               string                    `json:"lang,omitempty" jsonschema:"Optional language for plain-language capability summaries (en|de)"`
	FactEntries        []MCPAssertFactEntry      `json:"factEntries,omitempty" jsonschema:"For action=deploy_rulebook: multi-tier ground fact groups pre-validated and committed atomically"`
	RuleEntries        []MCPCommitRuleEntry      `json:"ruleEntries,omitempty" jsonschema:"For action=deploy_rulebook: multi-tier stratified Horn clauses pre-validated and committed atomically"`
	PublishOffer       bool                      `json:"publishOffer,omitempty" jsonschema:"For action=deploy_rulebook: also sign and publish Hub Capability Manifest in the same call"`
	AnchorAfter        bool                      `json:"anchorAfter,omitempty" jsonschema:"For action=deploy_rulebook: anchor shard on BSV after committing facts and rules"`
	Async              bool                      `json:"async,omitempty" jsonschema:"For action=anchor: start anchoring asynchronously and return immediately"`
	IncludeTransitions bool                      `json:"includeTransitions,omitempty" jsonschema:"For action=anchor or action=state: include decision transition history inline"`
	Predicates         []string                  `json:"predicates,omitempty" jsonschema:"Optional predicate filter for action=instance_dag"`
	KeyRingReq         *lattice.KeyRingRequest   `json:"keyRingRequest,omitempty" jsonschema:"For action=issue_keyring"`
	KeyRing            map[string]any            `json:"keyRing,omitempty" jsonschema:"Optional KeyRing JSON object for action=export_zip or instance_dag"`
	DomainEdges        []lattice.DomainEdge      `json:"domainEdges,omitempty" jsonschema:"For action=set_domains"`
	CounterpartyPubHex string                    `json:"counterpartyPubHex,omitempty" jsonschema:"For action=set_counterparty"`
	Query              string                    `json:"query,omitempty" jsonschema:"For action=ask_mounted_oracle: plain-English question for Public memory recall"`
	QueryAtom          string                    `json:"queryAtom,omitempty" jsonschema:"For action=ask_mounted_oracle: optional formal ground query atom"`
	QueryFacts         []string                  `json:"queryFacts,omitempty" jsonschema:"For action=ask_mounted_oracle: optional ephemeral input_*/req_*/case_* facts"`
	MaxPriceSats       uint64                    `json:"maxPriceSats,omitempty" jsonschema:"For action=ask_mounted_oracle: optional per-call cap (clamped to owner's Trusted Mount maxPriceSats)"`
	AllowPublicMemory  bool                      `json:"allowPublicMemory,omitempty" jsonschema:"For action=publish_offer: serve Public Markdown recall alongside Rules checks"`
	MemorySpace        string                    `json:"memorySpace,omitempty" jsonschema:"For action=publish_offer: Memory Space name for Public recall"`
}

type MCPVerifyJudgeInput struct {
	Action               string          `json:"action,omitempty" jsonschema:"bundle|token|lawbook|instance_dag|pr_proof|freshness_check|freshness_watch|freshness_list|freshness_unwatch (default: auto-detect)"`
	Token                string          `json:"token,omitempty" jsonschema:"nektarr1.* receipt token"`
	Tokens               []string        `json:"tokens,omitempty" jsonschema:"Optional batch of nektarr1.* receipt tokens verified in a single call"`
	Markdown             string          `json:"markdown,omitempty" jsonschema:"Optional PR / handoff Markdown containing embedded nektarr1.* or nektarp1.* tokens"`
	Bundle               json.RawMessage `json:"bundle,omitempty" jsonschema:"Standalone .receipt.json AuditBundle JSON object"`
	InstanceDAG          json.RawMessage `json:"instanceDag,omitempty" jsonschema:"Signed §17 InstanceDAGBundle JSON object"`
	DisclosureKeyRing    json.RawMessage `json:"disclosureKeyRing,omitempty" jsonschema:"Optional higher-tier GGM KeyRing JSON to decrypt redacted SealedEnvelopes offline"`
	LawBookJSON          json.RawMessage `json:"lawBookJson,omitempty" jsonschema:"Signed RFC 8259 JSON Rules snapshot"`
	LawBookJSONPath      string          `json:"lawBookJsonPath,omitempty" jsonschema:"Local file path to a signed .json Rules snapshot"`
	QueryAtom            string          `json:"queryAtom,omitempty" jsonschema:"Optional query atom for independent offline JSON Rules replay"`
	ExpectedIssuerPubHex string          `json:"expectedIssuerPubHex,omitempty" jsonschema:"Optional pinned issuer pubkey hex"`
	OfflineStructural    bool            `json:"offlineStructural,omitempty" jsonschema:"Verify SPV structure offline without network tracker"`
	AllowUnanchored      bool            `json:"allowUnanchored,omitempty" jsonschema:"Accept signed unanchored draft bundles"`
	Shard                string          `json:"shard,omitempty" jsonschema:"Optional local Space name for freshness_check"`
	ShardTag             string          `json:"shardTag,omitempty" jsonschema:"64-hex pseudonymous shardTag for freshness_*"`
	OldBatchN            int64           `json:"oldBatchN,omitempty" jsonschema:"Batch number where fragment was anchored"`
	OldLeafHex           string          `json:"oldLeafHex,omitempty" jsonschema:"64-hex fragment Leaf digest for freshness_*"`
	Label                string          `json:"label,omitempty" jsonschema:"Optional label for freshness_watch"`
	FreshHubs            []string        `json:"freshHubs,omitempty" jsonschema:"Optional Overlay Hub origins for freshness_check/watch"`
	Offline              bool            `json:"offline,omitempty" jsonschema:"Skip network Overlay Hub queries"`
	Force                bool            `json:"force,omitempty" jsonschema:"Bypass 5-minute freshness cache"`
}

type MCPStoreInput struct {
	Action         string `json:"action" jsonschema:"config|pool_list|pool_submit|pool_endorse|pool_evaluate"`
	SubmissionID   string `json:"submissionId,omitempty" jsonschema:"Community pool submission ID"`
	Title          string `json:"title,omitempty" jsonschema:"Community Markdown note title"`
	AuthorPubHex   string `json:"authorPubHex,omitempty" jsonschema:"Author compressed secp256k1 pubkey hex"`
	Markdown       string `json:"markdown,omitempty" jsonschema:"Community Markdown content for quarantine"`
	PayerPubHex    string `json:"payerPubHex,omitempty" jsonschema:"Endorsing payer compressed secp256k1 pubkey hex"`
	PayerSigHex    string `json:"payerSigHex,omitempty" jsonschema:"Endorsing payer signature hex"`
	PaymentBeefHex string `json:"paymentBeefHex,omitempty" jsonschema:"Settled SPV AtomicBEEF endorsement payment hex"`
	AgentID        string `json:"agentId,omitempty" jsonschema:"Agent ID for pool_evaluate"`
}

func isNonOperatorCaller(auth CallerAuth) bool {
	return auth.IsCapabilityBearer || !auth.IsOperator
}

func requireOperatorForJudgeTool(ctx context.Context, toolName string) error {
	if auth, ok := CallerAuthFromContext(ctx); ok && isNonOperatorCaller(auth) {
		return fmt.Errorf("ERR_OPERATOR_REQUIRED: %s requires operator authentication", toolName)
	}
	return nil
}

func resolveMCPLedger(space, ledger, shard string) string {
	for _, cand := range []string{space, ledger, shard} {
		if s := strings.TrimSpace(cand); s != "" {
			return s
		}
	}
	return ""
}

func (tb *Toolbox) ExecAssertFact(ctx context.Context, in MCPAssertFactInput) (any, error) {
	topTier, err := resolveJudgeZoneToTier(in.Zone, in.Tier)
	if err != nil {
		return nil, err
	}
	targetLedger := resolveMCPLedger(in.Space, in.Ledger, in.Shard)
	if len(in.Entries) > 0 {
		if len(in.Entries) > 32 {
			return nil, fmt.Errorf("rules(add_facts) entries supports at most 32 groups per call (got %d)", len(in.Entries))
		}
		entryTiers := make([]int, len(in.Entries))
		for i, e := range in.Entries {
			fallback := e.Tier
			if e.Zone == "" && e.Tier == 0 && in.Zone != "" {
				fallback = topTier
			}
			et, zErr := resolveJudgeZoneToTier(e.Zone, fallback)
			if zErr != nil {
				return nil, fmt.Errorf("rules(add_facts) entries[%d]: %w", i, zErr)
			}
			if wErr := enforceJudgeWriteAccess(ctx, "rules(add_facts)", targetLedger, et, "facts", in.Anchor); wErr != nil {
				return nil, wErr
			}
			entryTiers[i] = et
		}
		results := make([]any, 0, len(in.Entries))
		for i, e := range in.Entries {
			dom := e.Domain
			if dom == "" {
				dom = in.Domain
			}
			res, err := tb.mem.AssertFact(ctx, judge.AssertFactInput{
				Shard:       targetLedger,
				Tier:        entryTiers[i],
				Domain:      dom,
				Path:        e.Path,
				Atoms:       e.Atoms,
				Assertions:  e.Assertions,
				ILangSource: e.ILangSource,
				Annotation:  e.Annotation,
				Refines:     e.Refines,
				CodePins:    e.CodePins,
				Anchor:      in.Anchor && i == len(in.Entries)-1,
			})
			if err != nil {
				return nil, fmt.Errorf("rules(add_facts) entries[%d]: %w", i, err)
			}
			results = append(results, res)
		}
		return map[string]any{
			"ok":      true,
			"space":   targetLedger,
			"ledger":  targetLedger,
			"shard":   targetLedger,
			"count":   len(results),
			"results": results,
		}, nil
	}
	if err := enforceJudgeWriteAccess(ctx, "rules(add_facts)", targetLedger, topTier, "facts", in.Anchor); err != nil {
		return nil, err
	}
	return tb.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:       targetLedger,
		Tier:        topTier,
		Domain:      in.Domain,
		Path:        in.Path,
		Atoms:       in.Atoms,
		Assertions:  in.Assertions,
		ILangSource: in.ILangSource,
		Annotation:  in.Annotation,
		Refines:     in.Refines,
		CodePins:    in.CodePins,
		Anchor:      in.Anchor,
	})
}

func (tb *Toolbox) ExecCommitRule(ctx context.Context, in MCPCommitRuleInput) (any, error) {
	topTier, err := resolveJudgeZoneToTier(in.Zone, in.Tier)
	if err != nil {
		return nil, err
	}
	targetLedger := resolveMCPLedger(in.Space, in.Ledger, in.Shard)
	if len(in.Entries) > 0 {
		if len(in.Entries) > 32 {
			return nil, fmt.Errorf("rules(add_rules) entries supports at most 32 groups per call (got %d)", len(in.Entries))
		}
		entryTiers := make([]int, len(in.Entries))
		for i, e := range in.Entries {
			kind := e.Kind
			if kind == "" {
				kind = in.Kind
			}
			fallback := e.Tier
			if e.Zone == "" && e.Tier == 0 && in.Zone != "" {
				fallback = topTier
			}
			et, zErr := resolveJudgeZoneToTier(e.Zone, fallback)
			if zErr != nil {
				return nil, fmt.Errorf("rules(add_rules) entries[%d]: %w", i, zErr)
			}
			if wErr := enforceJudgeWriteAccess(ctx, "rules(add_rules)", targetLedger, et, kind, in.Anchor); wErr != nil {
				return nil, wErr
			}
			entryTiers[i] = et
		}
		results := make([]any, 0, len(in.Entries))
		for i, e := range in.Entries {
			kind := e.Kind
			if kind == "" {
				kind = in.Kind
			}
			dom := e.Domain
			if dom == "" {
				dom = in.Domain
			}
			if strings.EqualFold(strings.TrimSpace(kind), "policy") {
				dag, err := tb.mem.CommitPolicy(ctx, judge.CommitPolicyInput{
					Name:        e.Name,
					Rules:       e.Rules,
					ILangSource: e.ILangSource,
					Merge:       e.Merge,
				})
				if err != nil {
					return nil, fmt.Errorf("rules(add_rules) entries[%d]: %w", i, err)
				}
				results = append(results, map[string]any{
					"ok":         true,
					"policyRoot": dag.RootHex(),
					"ruleCount":  len(dag.Rules()),
					"rules":      dag.Rules(),
				})
				continue
			}
			res, err := tb.mem.CommitRules(ctx, judge.CommitRulesInput{
				Shard:       targetLedger,
				Tier:        entryTiers[i],
				Domain:      dom,
				Path:        e.Path,
				Rules:       e.Rules,
				Axioms:      e.Axioms,
				ILangSource: e.ILangSource,
				Refines:     e.Refines,
				CodePins:    e.CodePins,
				Anchor:      in.Anchor && i == len(in.Entries)-1,
			})
			if err != nil {
				return nil, fmt.Errorf("rules(add_rules) entries[%d]: %w", i, err)
			}
			results = append(results, res)
		}
		return map[string]any{
			"ok":      true,
			"space":   targetLedger,
			"ledger":  targetLedger,
			"shard":   targetLedger,
			"count":   len(results),
			"results": results,
		}, nil
	}
	if err := enforceJudgeWriteAccess(ctx, "rules(add_rules)", targetLedger, topTier, in.Kind, in.Anchor); err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(in.Kind), "policy") {
		dag, err := tb.mem.CommitPolicy(ctx, judge.CommitPolicyInput{
			Name:        in.Name,
			Rules:       in.Rules,
			ILangSource: in.ILangSource,
			Merge:       in.Merge,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":         true,
			"policyRoot": dag.RootHex(),
			"ruleCount":  len(dag.Rules()),
			"rules":      dag.Rules(),
		}, nil
	}
	return tb.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard:       targetLedger,
		Tier:        topTier,
		Domain:      in.Domain,
		Path:        in.Path,
		Rules:       in.Rules,
		Axioms:      in.Axioms,
		ILangSource: in.ILangSource,
		Refines:     in.Refines,
		CodePins:    in.CodePins,
		Anchor:      in.Anchor,
	})
}

func decodeOptionalKeyRing(raw json.RawMessage) (*lattice.KeyRing, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var kr lattice.KeyRing
	if err := json.Unmarshal(raw, &kr); err != nil {
		return nil, fmt.Errorf("invalid keyRing JSON: %w", err)
	}
	return &kr, nil
}

func decodeOptionalKeyRingMap(raw map[string]any) (*lattice.KeyRing, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode keyRing object: %w", err)
	}
	return decodeOptionalKeyRing(b)
}

type MCPAdjudicateCompactResult struct {
	Verdict              protocol.AdjudicationVerdict  `json:"verdict"`
	QueryAtom            string                        `json:"queryAtom"`
	Space                string                        `json:"space,omitempty"`
	Shard                string                        `json:"shard"`
	ReceiptToken         string                        `json:"receiptToken"`
	VerifyURL            string                        `json:"verifyUrl,omitempty"`
	ReceiptVerifiedLocal bool                          `json:"receiptVerifiedLocal,omitempty"`
	AnchorStatus         string                        `json:"anchorStatus,omitempty"`
	Finality             string                        `json:"finality,omitempty"`
	DerivedAtom          string                        `json:"derivedAtom,omitempty"`
	RuleText             string                        `json:"ruleText,omitempty"`
	DerivedTier          int                           `json:"derivedTier"`
	Zone                 string                        `json:"zone,omitempty"`
	TransitionID         string                        `json:"transitionId,omitempty"`
	AnchorTxID           string                        `json:"anchorTxid,omitempty"`
	ABoxRoot             string                        `json:"aboxRoot,omitempty"`
	RulesRoot            string                        `json:"rulesRoot,omitempty"`
	ClearanceRoot        string                        `json:"clearanceRoot,omitempty"`
	DenialSource         string                        `json:"denialSource,omitempty"`
	DiagnosticHint       string                        `json:"diagnosticHint,omitempty"`
	AttestationOnly      bool                          `json:"attestationOnly,omitempty"`
	HonestyNote          string                        `json:"honestyNote,omitempty"`
	TruthNote            string                        `json:"truthNote,omitempty"`
	CompiledOutput       *render.CompiledOutput        `json:"compiledOutput,omitempty"`
	ILangEscalated       bool                          `json:"ilangEscalated,omitempty"`
	EscalationID         string                        `json:"escalationId,omitempty"`
	Failure              *protocol.FailurePresentation `json:"failure,omitempty"`
	OfferID              string                        `json:"offerId,omitempty"`
	PaidSats             uint64                        `json:"paidSats,omitempty"`
	PaidTxID             string                        `json:"paidTxid,omitempty"`
	VerifiedOffline      bool                          `json:"verifiedOffline,omitempty"`
	RulesRootMatched     bool                          `json:"rulesRootMatched,omitempty"`
}

type MCPAdjudicateBatchCompactResult struct {
	Space         string                       `json:"space,omitempty"`
	Ledger        string                       `json:"ledger"`
	Shard         string                       `json:"shard"`
	Count         int                          `json:"count"`
	MaxTier       *int                         `json:"maxTier,omitempty"`
	ClearanceRoot string                       `json:"clearanceRoot,omitempty"`
	AnchorTxID    string                       `json:"anchorTxid,omitempty"`
	Results       []MCPAdjudicateCompactResult `json:"results"`
	TruthNote     string                       `json:"truthNote"`
}

func plainZoneFromTier(tier int) string {
	switch {
	case tier >= 80:
		return "locked_vault"
	case tier > 0:
		return "working_memory"
	default:
		return "public"
	}
}

func compactAdjudicateResult(r *judge.AdjudicateResult, includeTruthNote, includeCompiled bool) MCPAdjudicateCompactResult {
	out := MCPAdjudicateCompactResult{
		Verdict:              r.Verdict,
		QueryAtom:            r.QueryAtom,
		Space:                r.Shard,
		Shard:                r.Shard,
		ReceiptToken:         r.ReceiptToken,
		VerifyURL:            r.VerifyURL,
		ReceiptVerifiedLocal: r.ReceiptVerifiedLocal,
		AnchorStatus:         r.AnchorStatus,
		Finality:             r.Finality,
		DerivedTier:          r.DerivedTier,
		Zone:                 plainZoneFromTier(r.DerivedTier),
		TransitionID:         r.Transition.ID,
		AnchorTxID:           r.Transition.AnchorTxID,
		ABoxRoot:             r.ABoxRoot,
		RulesRoot:            r.RulesRoot,
		ClearanceRoot:        r.ClearanceRoot,
		DenialSource:         r.DenialSource,
		DiagnosticHint:       r.DiagnosticHint,
		AttestationOnly:      r.AttestationOnly,
		HonestyNote:          r.HonestyNote,
		ILangEscalated:       r.ILangEscalated,
		EscalationID:         r.EscalationID,
		Failure:              r.Failure,
	}
	if r.Proof != nil {
		out.DerivedAtom, out.RuleText = r.Proof.DerivedAtom, r.Proof.RuleText
	}
	if includeTruthNote {
		out.TruthNote = r.TruthNote
	}
	if includeCompiled {
		out.CompiledOutput = r.CompiledOutput
	}
	return out
}

func (tb *Toolbox) execPaidHubOfferAdjudicate(ctx context.Context, in MCPAdjudicateInput) (any, error) {
	hubURL := strings.TrimSpace(in.HubURL)
	offerID := strings.TrimSpace(in.OfferID)
	if offerID == "" {
		return nil, errors.New("adjudicate external paid offer requires offerId")
	}
	if hubURL == "" {
		hubURL = tb.defaultPrimaryHubURL()
	}
	if hubURL == "" {
		return nil, errors.New("adjudicate external paid offer requires hubUrl")
	}
	maxPrice := in.MaxPriceSats
	if maxPrice == 0 {
		maxPrice = 100
	}
	payFn := func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
		return verdictstore.BuildBRC105PaymentHeaderWithMemo(pCtx, tb.mem.Chain(), payeePubHex, sats, memo)
	}
	toCompact := func(pr *judge.QueryPaidOfferResult) MCPAdjudicateCompactResult {
		var out MCPAdjudicateCompactResult
		if pr.AdjudicationResult != nil {
			out = compactAdjudicateResult(pr.AdjudicationResult, false, len(in.Queries) == 0)
		} else {
			out = MCPAdjudicateCompactResult{Verdict: pr.Verdict, QueryAtom: pr.QueryAtom, Space: pr.Shard, Shard: pr.Shard, ReceiptToken: pr.ReceiptToken, VerifyURL: pr.VerifyURL}
		}
		out.OfferID, out.PaidSats, out.PaidTxID, out.VerifiedOffline, out.RulesRootMatched = pr.OfferID, pr.PaidSats, pr.PaidTxID, pr.VerifiedOffline, pr.RulesRootMatched
		return out
	}

	if len(in.Queries) > 0 {
		if len(in.Queries) > 32 {
			return nil, fmt.Errorf("adjudicate paid batch supports at most 32 queries (got %d)", len(in.Queries))
		}
		batchItems := make([]judge.QueryPaidOfferBatchItem, 0, len(in.Queries))
		for _, q := range in.Queries {
			qFacts := q.QueryFacts
			if len(qFacts) == 0 && len(in.QueryFacts) > 0 {
				qFacts = in.QueryFacts
			}
			batchItems = append(batchItems, judge.QueryPaidOfferBatchItem{
				QueryAtom:            q.QueryAtom,
				ProhibitionQueryAtom: q.ProhibitionQueryAtom,
				QueryFacts:           qFacts,
			})
		}
		batchCap := maxPrice
		if in.MaxPriceSats == 0 {
			batchCap = maxPrice * uint64(len(batchItems))
		}
		br, err := tb.mem.QueryPaidHubOfferBatch(ctx, judge.QueryPaidOfferBatchInput{
			HubURL:       hubURL,
			OfferID:      offerID,
			Queries:      batchItems,
			MaxPriceSats: batchCap,
			PayBRC105:    payFn,
		})
		if err != nil {
			return nil, fmt.Errorf("adjudicate paid batch offer %q: %w", offerID, err)
		}
		results := make([]MCPAdjudicateCompactResult, 0, len(br.Results))
		for _, pr := range br.Results {
			results = append(results, toCompact(pr))
		}
		return map[string]any{
			"hubUrl":           hubURL,
			"offerId":          offerID,
			"space":            br.Shard,
			"ledger":           br.Shard,
			"count":            len(results),
			"totalPaidSats":    br.TotalPaidSats,
			"paidTxid":         br.PaidTxID,
			"idempotentReplay": br.IdempotentReplay,
			"results":          results,
			"truthNote":        reasoning.TruthNote,
		}, nil
	}

	pr, err := tb.mem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:               hubURL,
		OfferID:              offerID,
		QueryAtom:            in.QueryAtom,
		ProhibitionQueryAtom: in.ProhibitionQueryAtom,
		QueryFacts:           in.QueryFacts,
		MaxPriceSats:         maxPrice,
		PayBRC105:            payFn,
	})
	if err != nil {
		return nil, err
	}
	out := toCompact(pr)
	out.TruthNote = reasoning.TruthNote
	return out, nil
}

func (tb *Toolbox) ExecAdjudicate(ctx context.Context, in MCPAdjudicateInput) (any, error) {
	if strings.TrimSpace(in.OfferID) != "" {
		if err := requireOperatorForJudgeTool(ctx, "adjudicate"); err != nil {
			return nil, err
		}
		return tb.execPaidHubOfferAdjudicate(ctx, in)
	}
	kr, err := decodeOptionalKeyRingMap(in.KeyRing)
	if err != nil {
		return nil, err
	}
	effMaxTier, err := resolveJudgeMaxZoneCap(ctx, in.MaxZone, in.MaxTier)
	if err != nil {
		return nil, err
	}
	exportBundle := in.IncludeBundle
	auth, hasAuth := CallerAuthFromContext(ctx)
	if hasAuth && isDockedWorkingMemoryCaller(auth) {
		if vErr := validateDockedKeyRingNoVault(kr); vErr != nil {
			return nil, vErr
		}
	}
	isDelegated := hasAuth && isExternalCapabilityOnlyCaller(auth)

	if len(in.Queries) > 0 {
		batchQueries := make([]judge.AdjudicateBatchQuery, 0, len(in.Queries))
		for _, q := range in.Queries {
			qFacts := q.QueryFacts
			if len(qFacts) == 0 && len(in.QueryFacts) > 0 {
				qFacts = in.QueryFacts
			}
			batchQueries = append(batchQueries, judge.AdjudicateBatchQuery{
				QueryAtom:             q.QueryAtom,
				ProhibitionQueryAtom:  q.ProhibitionQueryAtom,
				QueryFacts:            qFacts,
				PolicyAction:          q.PolicyAction,
				PolicyResource:        q.PolicyResource,
				ContextAttrs:          q.ContextAttrs,
				ILangJudgeBlock:       q.ILangJudgeBlock,
				ILangVectorBPS:        q.ILangVectorBPS,
				PresentationPlan:      q.PresentationPlan,
				CausalParentDecisions: q.CausalParentDecisions,
			})
		}
		batchIn := judge.AdjudicateBatchInput{
			Shard:                 resolveMCPLedger(in.Space, in.Ledger, in.Shard),
			Queries:               batchQueries,
			KeyRing:               kr,
			MaxTier:               effMaxTier,
			AtAnchor:              in.AtAnchor,
			PolicyPrincipal:       in.PolicyPrincipal,
			ContextAttrs:          in.ContextAttrs,
			Delegations:           in.Delegations,
			CausalParentDecisions: in.CausalParentDecisions,
			ConsensusTimeMS:       in.ConsensusTimeMS,
			MaxDisclosedTier:      in.MaxDisclosedTier,
			ExportBundle:          new(false),
		}
		if hasAuth && !auth.IsOperator {
			batchIn.PolicyPrincipal = nil
		}
		if isDelegated {
			batchIn.RequireExplicitKeyRing = true
			batchIn.AuthenticatedCallerPubHex = auth.CallerPubHex
		}
		res, err := tb.mem.AdjudicateBatch(ctx, batchIn)
		if err != nil {
			return nil, err
		}
		compact := make([]MCPAdjudicateCompactResult, 0, len(res.Results))
		for i, item := range res.Results {
			compact = append(compact, compactAdjudicateResult(item, false, in.Queries[i].PresentationPlan != nil))
		}
		return MCPAdjudicateBatchCompactResult{
			Space:         res.Ledger,
			Ledger:        res.Ledger,
			Shard:         res.Ledger,
			Count:         res.Count,
			MaxTier:       res.MaxTier,
			ClearanceRoot: res.ClearanceRoot,
			AnchorTxID:    res.AnchorTxID,
			Results:       compact,
			TruthNote:     res.TruthNote,
		}, nil
	}

	adjIn := judge.AdjudicateInput{
		Shard:                 resolveMCPLedger(in.Space, in.Ledger, in.Shard),
		QueryAtom:             in.QueryAtom,
		ProhibitionQueryAtom:  in.ProhibitionQueryAtom,
		QueryFacts:            in.QueryFacts,
		KeyRing:               kr,
		MaxTier:               effMaxTier,
		AtAnchor:              in.AtAnchor,
		PolicyPrincipal:       in.PolicyPrincipal,
		PolicyAction:          in.PolicyAction,
		PolicyResource:        in.PolicyResource,
		ContextAttrs:          in.ContextAttrs,
		ILangJudgeBlock:       in.ILangJudgeBlock,
		ILangVectorBPS:        in.ILangVectorBPS,
		PresentationPlan:      in.PresentationPlan,
		Delegations:           in.Delegations,
		CausalParentDecisions: in.CausalParentDecisions,
		ConsensusTimeMS:       in.ConsensusTimeMS,
		MaxDisclosedTier:      in.MaxDisclosedTier,
		ExportBundle:          &exportBundle,
	}
	if hasAuth && !auth.IsOperator {
		adjIn.PolicyPrincipal = nil
	}
	if isDelegated {
		adjIn.RequireExplicitKeyRing = true
		adjIn.AuthenticatedCallerPubHex = auth.CallerPubHex
	}
	res, err := tb.mem.Adjudicate(ctx, adjIn)
	if err != nil || in.IncludeBundle {
		return res, err
	}
	return compactAdjudicateResult(res, true, true), nil
}
