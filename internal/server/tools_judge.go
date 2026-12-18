package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// --- 5 Glass Wall Robot Judge Governor MCP Tools (`judge` default profile) ---

type MCPAssertFactEntry struct {
	Tier        int                       `json:"tier,omitempty" jsonschema:"CLKA clearance tier (0=public/prohibitions, 25=standard, 80=restricted)"`
	Domain      string                    `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: general)"`
	Path        string                    `json:"path,omitempty" jsonschema:"Optional logical Git path"`
	Atoms       []string                  `json:"atoms,omitempty" jsonschema:"Strict ground Mangle Datalog atoms"`
	Assertions  []core.CanonicalAssertion `json:"assertions,omitempty" jsonschema:"Typed CanonicalAssertions"`
	ILangSource string                    `json:"ilangSource,omitempty" jsonschema:"Optional canonical iLang v5.0 source"`
	Annotation  string                    `json:"annotation,omitempty" jsonschema:"Non-executable human display note"`
	Refines     []core.RefinementEdge     `json:"refines,omitempty" jsonschema:"Optional acyclic AORG refinement edges"`
	CodePins    []core.CodePinRef         `json:"codePins,omitempty" jsonschema:"Optional AST-pinned source code commitments"`
}

type MCPAssertFactInput struct {
	Ledger      string                    `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	Tier        int                       `json:"tier,omitempty" jsonschema:"CLKA clearance tier (0=public/prohibitions, 25=standard, 80=restricted)"`
	Domain      string                    `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: general)"`
	Path        string                    `json:"path,omitempty" jsonschema:"Optional logical Git path for computeDelta/invertDelta history"`
	Atoms       []string                  `json:"atoms,omitempty" jsonschema:"PRIMARY: strict ground Mangle Datalog atoms, e.g. [\"allergy(\\\"maya\\\", \\\"penicillin\\\")\", \"med_request(\\\"maya\\\", \\\"ibuprofen\\\", 400)\"] (raw prose rejected)"`
	Assertions  []core.CanonicalAssertion `json:"assertions,omitempty" jsonschema:"Typed CanonicalAssertions validated against predicate_schema/3"`
	ILangSource string                    `json:"ilangSource,omitempty" jsonschema:"Advanced/optional: strict iLang v5.0 ::FACT blocks; prefer atoms[] or entries[] for domain facts"`
	Annotation  string                    `json:"annotation,omitempty" jsonschema:"Non-executable human display note (never fed to Mangle)"`
	Refines     []core.RefinementEdge     `json:"refines,omitempty" jsonschema:"Optional acyclic AORG refinement/premise edges"`
	CodePins    []core.CodePinRef         `json:"codePins,omitempty" jsonschema:"Optional AST-pinned source code commitments"`
	Entries     []MCPAssertFactEntry      `json:"entries,omitempty" jsonschema:"Optional multi-tier batch of fact groups committed in a single call"`
	Anchor      bool                      `json:"anchor,omitempty" jsonschema:"Anchor immediately on BSV NektarAnchor"`
}

type MCPCommitRuleEntry struct {
	Kind        string                    `json:"kind,omitempty" jsonschema:"rules (default) | policy"`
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
	Ledger      string                    `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	Kind        string                    `json:"kind,omitempty" jsonschema:"rules (default: tier-sealed Horn clauses) | policy (v2 PolicyDAG)"`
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
	QueryAtom            string                   `json:"queryAtom" jsonschema:"Strict ground Mangle query atom to prove or refute"`
	ProhibitionQueryAtom string                   `json:"prohibitionQueryAtom,omitempty" jsonschema:"Optional formal prohibition query atom producing DENIED proof"`
	QueryFacts           []string                 `json:"queryFacts,omitempty" jsonschema:"Optional ephemeral caller-supplied ground facts (strictly input_*/req_*/case_* predicates) evaluated alongside the Rulebook without mutating it"`
	PolicyAction         string                   `json:"policyAction,omitempty" jsonschema:"Optional PolicyDAG action"`
	PolicyResource       *policy.Resource         `json:"policyResource,omitempty" jsonschema:"Optional PolicyDAG resource"`
	ContextAttrs         map[string]string        `json:"contextAttrs,omitempty" jsonschema:"Optional per-query PolicyDAG context attributes"`
	ILangJudgeBlock      string                   `json:"ilangJudgeBlock,omitempty" jsonschema:"Optional 4-line ::JUDGE{v5.0} block"`
	ILangVectorBPS       map[string]int64         `json:"ilangVectorBps,omitempty" jsonschema:"Optional 11-dim iLang v5.0 vector in integer basis points"`
	PresentationPlan     *render.PresentationPlan `json:"presentationPlan,omitempty" jsonschema:"Optional untrusted LLM PresentationPlan"`
}

type MCPAdjudicateInput struct {
	Ledger               string                   `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	HubURL               string                   `json:"hubUrl,omitempty" jsonschema:"External paid Rulebook mode: Hub URL hosting the provider's signed Capability Manifest"`
	OfferID              string                   `json:"offerId,omitempty" jsonschema:"External paid Rulebook mode: Offer ID discovered on hubUrl; pays via BRC-105 HTTP 402 and verifies AuditBundle + RulesRoot offline"`
	MaxPriceSats         uint64                   `json:"maxPriceSats,omitempty" jsonschema:"External paid Rulebook mode: buyer maximum satoshis willing to pay per check (default: 100)"`
	QueryAtom            string                   `json:"queryAtom,omitempty" jsonschema:"Strict ground Mangle query atom to prove or refute (omit when using queries[])"`
	ProhibitionQueryAtom string                   `json:"prohibitionQueryAtom,omitempty" jsonschema:"Optional formal prohibition query atom producing DENIED proof"`
	QueryFacts           []string                 `json:"queryFacts,omitempty" jsonschema:"Optional ephemeral caller-supplied ground facts (strictly input_*/req_*/case_* predicates) evaluated without persisting them"`
	Queries              []MCPAdjudicateQuery     `json:"queries,omitempty" jsonschema:"Optional batch of ground queries evaluated in a single call against one shared Law Book snapshot (or paid external Hub offer)"`
	KeyRing              map[string]any           `json:"keyRing,omitempty" jsonschema:"Optional signed GGM KeyRing JSON object bounding decryption mathematically"`
	MaxTier              *int                     `json:"maxTier,omitempty" jsonschema:"Optional operator-only CLKA tier ceiling (e.g. 25 excludes Tier 80 secrets via a real GGM KeyRing); rejected for delegated agents"`
	AtAnchor             *int64                   `json:"atAnchor,omitempty" jsonschema:"Optional historical anchor batch N for deterministic time-travel replay"`
	PolicyPrincipal      *policy.Principal        `json:"policyPrincipal,omitempty" jsonschema:"Optional PolicyDAG principal"`
	PolicyAction         string                   `json:"policyAction,omitempty" jsonschema:"Optional PolicyDAG action"`
	PolicyResource       *policy.Resource         `json:"policyResource,omitempty" jsonschema:"Optional PolicyDAG resource"`
	ContextAttrs         map[string]string        `json:"contextAttrs,omitempty" jsonschema:"Optional PolicyDAG context attributes"`
	ILangJudgeBlock      string                   `json:"ilangJudgeBlock,omitempty" jsonschema:"Optional 4-line ::JUDGE{v5.0} block recomputed server-side via zero-float EvalFV5Fixed"`
	ILangVectorBPS       map[string]int64         `json:"ilangVectorBps,omitempty" jsonschema:"Optional 11-dim iLang v5.0 vector in integer basis points (0..10000)"`
	PresentationPlan     *render.PresentationPlan `json:"presentationPlan,omitempty" jsonschema:"Optional untrusted LLM PresentationPlan compiled safely via internal/render"`
	Delegations          []reasoning.Delegation   `json:"delegations,omitempty" jsonschema:"Optional §16 multi-agent signed Delegation records"`
	ConsensusTimeMS      int64                    `json:"consensusTimeMs,omitempty" jsonschema:"Optional consensus timestamp in unix ms"`
	MaxDisclosedTier     *int                     `json:"maxDisclosedTier,omitempty" jsonschema:"Optional disclosure tier ceiling; higher-tier citations embed CLKA SealedEnvelopes"`
	IncludeBundle        bool                     `json:"includeBundle,omitempty" jsonschema:"Expert single-query only (~50 KB raw AuditBundle JSON); omit for normal checks — official receiptToken and verifyUrl are ALWAYS returned inline by default"`
}

type MCPLedgerInput struct {
	Action             string                       `json:"action" jsonschema:"schema|state|transitions|anchor|export_zip|instance_dag|issue_keyring|rotate_epoch|set_domains|get_domains|set_counterparty|automaton_deploy|automaton_step|automaton_halt|automaton_get|publish_offer|discover_offers|offer_manifest|revoke_offer|deploy_rulebook"`
	Ledger             string                       `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	MaxTier            *int                         `json:"maxTier,omitempty" jsonschema:"Optional CLKA clearance ceiling for action=schema or action=state (e.g. 25 hides Tier 80)"`
	IncludeRules       bool                         `json:"includeRules,omitempty" jsonschema:"For action=state: include tier-bounded predicates, requiredInputs, and visible rules inline"`
	HubURL             string                       `json:"hubUrl,omitempty" jsonschema:"Hub base URL for publish_offer, discover_offers, offer_manifest, revoke_offer, or deploy_rulebook"`
	OfferID            string                       `json:"offerId,omitempty" jsonschema:"Offer identifier for publish_offer, offer_manifest, revoke_offer, or deploy_rulebook"`
	Title              string                       `json:"title,omitempty" jsonschema:"Human-readable offer title for publish_offer or deploy_rulebook"`
	Summary            string                       `json:"summary,omitempty" jsonschema:"Short description of what the pay-per-use Rulebook validates (publish_offer or deploy_rulebook)"`
	Category           string                       `json:"category,omitempty" jsonschema:"Optional offer category (publish_offer or deploy_rulebook)"`
	AdjudicateURL      string                       `json:"adjudicateUrl,omitempty" jsonschema:"Optional public POST /v1/adjudicate URL (omit or set tunnel=true to auto-relay via Hub outbound reverse-tunnel)"`
	Tunnel             bool                         `json:"tunnel,omitempty" jsonschema:"Enable NAT-traversal outbound SSE reverse-tunnel via hubUrl (no public HTTPS server needed)"`
	MaxPublicTier      int                          `json:"maxPublicTier,omitempty" jsonschema:"Highest CLKA clearance tier reachable by external paid callers (default: 25; higher tiers stay cryptographically unreachable)"`
	VerdictPriceSats   uint64                       `json:"verdictPriceSats,omitempty" jsonschema:"Satoshis charged per BRC-105 paid verdict (publish_offer or deploy_rulebook)"`
	ABoxMode           string                       `json:"aboxMode,omitempty" jsonschema:"pinned | anchored_tip (default: anchored_tip) for publish_offer or deploy_rulebook"`
	TTLSeconds         int64                        `json:"ttlSeconds,omitempty" jsonschema:"Optional offer validity window in seconds (publish_offer or deploy_rulebook)"`
	ExpectedOutcomes   []hub.ExpectedVerdictSpec    `json:"expectedOutcomes,omitempty" jsonschema:"Optional documented example queries and expected verdicts in the signed Capability Manifest"`
	Lang               string                       `json:"lang,omitempty" jsonschema:"Optional language for plain-language capability summaries (en|de)"`
	FactEntries        []MCPAssertFactEntry         `json:"factEntries,omitempty" jsonschema:"For action=deploy_rulebook: multi-tier ground fact groups pre-validated and committed atomically"`
	RuleEntries        []MCPCommitRuleEntry         `json:"ruleEntries,omitempty" jsonschema:"For action=deploy_rulebook: multi-tier stratified Horn clauses pre-validated and committed atomically"`
	PublishOffer       bool                         `json:"publishOffer,omitempty" jsonschema:"For action=deploy_rulebook: also sign and publish Hub Capability Manifest in the same call"`
	AnchorAfter        bool                         `json:"anchorAfter,omitempty" jsonschema:"For action=deploy_rulebook: anchor shard on BSV after committing facts and rules"`
	Async              bool                         `json:"async,omitempty" jsonschema:"For action=anchor: start anchoring asynchronously and return immediately"`
	IncludeTransitions bool                         `json:"includeTransitions,omitempty" jsonschema:"For action=anchor or action=state: include decision transition history inline"`
	Predicates         []string                     `json:"predicates,omitempty" jsonschema:"Optional predicate filter for action=instance_dag"`
	KeyRingReq         *lattice.KeyRingRequest      `json:"keyRingRequest,omitempty" jsonschema:"For action=issue_keyring"`
	KeyRing            map[string]any               `json:"keyRing,omitempty" jsonschema:"Optional KeyRing JSON object for action=export_zip or instance_dag"`
	DomainEdges        []lattice.DomainEdge         `json:"domainEdges,omitempty" jsonschema:"For action=set_domains"`
	CounterpartyPubHex string                       `json:"counterpartyPubHex,omitempty" jsonschema:"For action=set_counterparty"`
	AutomatonID        string                       `json:"automatonId,omitempty" jsonschema:"For automaton_* actions"`
	DeploySpec         *memory.DeployAutomatonInput `json:"deploySpec,omitempty" jsonschema:"For action=automaton_deploy"`
	StepSpec           *memory.StepAutomatonInput   `json:"stepSpec,omitempty" jsonschema:"For action=automaton_step"`
}

type MCPVerifyJudgeInput struct {
	Action               string          `json:"action,omitempty" jsonschema:"bundle|token|lawbook|instance_dag (default: auto-detect)"`
	Token                string          `json:"token,omitempty" jsonschema:"nektarr1.* receipt token"`
	Tokens               []string        `json:"tokens,omitempty" jsonschema:"Optional batch of nektarr1.* receipt tokens verified in a single call"`
	Bundle               json.RawMessage `json:"bundle,omitempty" jsonschema:"Standalone .receipt.json AuditBundle JSON object"`
	InstanceDAG          json.RawMessage `json:"instanceDag,omitempty" jsonschema:"Signed §17 InstanceDAGBundle JSON object"`
	DisclosureKeyRing    json.RawMessage `json:"disclosureKeyRing,omitempty" jsonschema:"Optional higher-tier GGM KeyRing JSON to decrypt redacted SealedEnvelopes offline"`
	LawBookZipBase64     string          `json:"lawBookZipBase64,omitempty" jsonschema:"Base64-encoded signed .zip Law Book archive"`
	LawBookZipPath       string          `json:"lawBookZipPath,omitempty" jsonschema:"Local file path to a signed .zip Law Book archive (preferred over base64 for local offline verification)"`
	QueryAtom            string          `json:"queryAtom,omitempty" jsonschema:"Optional query atom for independent offline .zip Law Book replay"`
	ExpectedIssuerPubHex string          `json:"expectedIssuerPubHex,omitempty" jsonschema:"Optional pinned issuer pubkey hex"`
	OfflineStructural    bool            `json:"offlineStructural,omitempty" jsonschema:"Verify SPV structure offline without network tracker"`
	AllowUnanchored      bool            `json:"allowUnanchored,omitempty" jsonschema:"Accept signed unanchored draft bundles"`
}

type MCPStoreInput struct {
	Action        string `json:"action" jsonschema:"config|catalog|publish|order|complete"`
	Ledger        string `json:"ledger,omitempty" jsonschema:"Shard/ledger to publish"`
	Title         string `json:"title,omitempty" jsonschema:"Law Book listing title"`
	Description   string `json:"description,omitempty" jsonschema:"Law Book listing description"`
	PriceSats     uint64 `json:"priceSats,omitempty" jsonschema:"Price in satoshis"`
	ListingID     string `json:"listingId,omitempty" jsonschema:"Listing ID for action=order"`
	BuyerPubHex   string `json:"buyerPubHex,omitempty" jsonschema:"Buyer compressed secp256k1 pubkey hex"`
	OrderID       string `json:"orderId,omitempty" jsonschema:"Order ID for action=complete"`
	SettlementRef string `json:"settlementRef,omitempty" jsonschema:"64-hex BSV txid settlement reference"`
	CheckoutToken string `json:"checkoutToken,omitempty" jsonschema:"Verified enterprise fiat checkout token"`
}

func isDelegatedBRC104Agent(auth CallerAuth) bool {
	return auth.IsCapabilityBearer || (!auth.IsOperator && auth.CallerPubHex != "")
}

func requireOperatorForJudgeTool(ctx context.Context, toolName string) error {
	if auth, ok := CallerAuthFromContext(ctx); ok && isDelegatedBRC104Agent(auth) {
		return fmt.Errorf("ERR_OPERATOR_REQUIRED: %s requires operator authentication", toolName)
	}
	return nil
}

func (tb *Toolbox) ExecAssertFact(ctx context.Context, in MCPAssertFactInput) (any, error) {
	if err := requireOperatorForJudgeTool(ctx, "assert_fact"); err != nil {
		return nil, err
	}
	if len(in.Entries) > 0 {
		if len(in.Entries) > 32 {
			return nil, fmt.Errorf("assert_fact entries supports at most 32 groups per call (got %d)", len(in.Entries))
		}
		results := make([]any, 0, len(in.Entries))
		for i, e := range in.Entries {
			dom := e.Domain
			if dom == "" {
				dom = in.Domain
			}
			res, err := tb.mem.AssertFact(ctx, memory.AssertFactInput{
				Shard:       in.Ledger,
				Tier:        e.Tier,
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
				return nil, fmt.Errorf("assert_fact entries[%d]: %w", i, err)
			}
			results = append(results, res)
		}
		return map[string]any{
			"ok":      true,
			"ledger":  in.Ledger,
			"count":   len(results),
			"results": results,
		}, nil
	}
	return tb.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:       in.Ledger,
		Tier:        in.Tier,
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
	if err := requireOperatorForJudgeTool(ctx, "commit_rule"); err != nil {
		return nil, err
	}
	if len(in.Entries) > 0 {
		if len(in.Entries) > 32 {
			return nil, fmt.Errorf("commit_rule entries supports at most 32 groups per call (got %d)", len(in.Entries))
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
				dag, err := tb.mem.CommitPolicy(ctx, memory.CommitPolicyInput{
					Name:        e.Name,
					Rules:       e.Rules,
					ILangSource: e.ILangSource,
					Merge:       e.Merge,
				})
				if err != nil {
					return nil, fmt.Errorf("commit_rule entries[%d]: %w", i, err)
				}
				results = append(results, map[string]any{
					"ok":         true,
					"policyRoot": dag.RootHex(),
					"ruleCount":  len(dag.Rules()),
					"rules":      dag.Rules(),
				})
				continue
			}
			res, err := tb.mem.CommitRules(ctx, memory.CommitRulesInput{
				Shard:       in.Ledger,
				Tier:        e.Tier,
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
				return nil, fmt.Errorf("commit_rule entries[%d]: %w", i, err)
			}
			results = append(results, res)
		}
		return map[string]any{
			"ok":      true,
			"ledger":  in.Ledger,
			"count":   len(results),
			"results": results,
		}, nil
	}
	if strings.EqualFold(strings.TrimSpace(in.Kind), "policy") {
		dag, err := tb.mem.CommitPolicy(ctx, memory.CommitPolicyInput{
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
	return tb.mem.CommitRules(ctx, memory.CommitRulesInput{
		Shard:       in.Ledger,
		Tier:        in.Tier,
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
	Verdict              core.AdjudicationVerdict  `json:"verdict"`
	QueryAtom            string                    `json:"queryAtom"`
	Shard                string                    `json:"shard"`
	ReceiptToken         string                    `json:"receiptToken"`
	VerifyURL            string                    `json:"verifyUrl,omitempty"`
	ReceiptVerifiedLocal bool                      `json:"receiptVerifiedLocal,omitempty"`
	AnchorStatus         string                    `json:"anchorStatus,omitempty"`
	Finality             string                    `json:"finality,omitempty"`
	DerivedAtom          string                    `json:"derivedAtom,omitempty"`
	RuleText             string                    `json:"ruleText,omitempty"`
	DerivedTier          int                       `json:"derivedTier"`
	TransitionID         string                    `json:"transitionId,omitempty"`
	AnchorTxID           string                    `json:"anchorTxid,omitempty"`
	ABoxRoot             string                    `json:"aboxRoot,omitempty"`
	RulesRoot            string                    `json:"rulesRoot,omitempty"`
	ClearanceRoot        string                    `json:"clearanceRoot,omitempty"`
	DiagnosticHint       string                    `json:"diagnosticHint,omitempty"`
	AttestationOnly      bool                      `json:"attestationOnly,omitempty"`
	HonestyNote          string                    `json:"honestyNote,omitempty"`
	TruthNote            string                    `json:"truthNote,omitempty"`
	CompiledOutput       *render.CompiledOutput    `json:"compiledOutput,omitempty"`
	ILangEscalated       bool                      `json:"ilangEscalated,omitempty"`
	EscalationID         string                    `json:"escalationId,omitempty"`
	Failure              *core.FailurePresentation `json:"failure,omitempty"`
	OfferID              string                    `json:"offerId,omitempty"`
	PaidSats             uint64                    `json:"paidSats,omitempty"`
	PaidTxID             string                    `json:"paidTxid,omitempty"`
	VerifiedOffline      bool                      `json:"verifiedOffline,omitempty"`
	RulesRootMatched     bool                      `json:"rulesRootMatched,omitempty"`
}

type MCPAdjudicateBatchCompactResult struct {
	Ledger        string                       `json:"ledger"`
	Count         int                          `json:"count"`
	MaxTier       *int                         `json:"maxTier,omitempty"`
	ClearanceRoot string                       `json:"clearanceRoot,omitempty"`
	AnchorTxID    string                       `json:"anchorTxid,omitempty"`
	Results       []MCPAdjudicateCompactResult `json:"results"`
	TruthNote     string                       `json:"truthNote"`
}

func compactAdjudicateResult(r *memory.AdjudicateResult, includeTruthNote bool) MCPAdjudicateCompactResult {
	out := MCPAdjudicateCompactResult{
		Verdict:              r.Verdict,
		QueryAtom:            r.QueryAtom,
		Shard:                r.Shard,
		ReceiptToken:         r.ReceiptToken,
		VerifyURL:            r.VerifyURL,
		ReceiptVerifiedLocal: r.ReceiptVerifiedLocal,
		AnchorStatus:         r.AnchorStatus,
		Finality:             r.Finality,
		DerivedTier:          r.DerivedTier,
		TransitionID:         r.Transition.ID,
		AnchorTxID:           r.Transition.AnchorTxID,
		ABoxRoot:             r.ABoxRoot,
		RulesRoot:            r.RulesRoot,
		ClearanceRoot:        r.ClearanceRoot,
		DiagnosticHint:       r.DiagnosticHint,
		AttestationOnly:      r.AttestationOnly,
		HonestyNote:          r.HonestyNote,
		CompiledOutput:       r.CompiledOutput,
		ILangEscalated:       r.ILangEscalated,
		EscalationID:         r.EscalationID,
		Failure:              r.Failure,
	}
	if r.Proof != nil {
		out.DerivedAtom = r.Proof.DerivedAtom
		out.RuleText = r.Proof.RuleText
	}
	if includeTruthNote {
		out.TruthNote = r.TruthNote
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
	toCompact := func(pr *memory.QueryPaidOfferResult) MCPAdjudicateCompactResult {
		var out MCPAdjudicateCompactResult
		if pr.AdjudicationResult != nil {
			out = compactAdjudicateResult(pr.AdjudicationResult, false)
		} else {
			out = MCPAdjudicateCompactResult{
				Verdict:      pr.Verdict,
				QueryAtom:    pr.QueryAtom,
				Shard:        pr.Shard,
				ReceiptToken: pr.ReceiptToken,
				VerifyURL:    pr.VerifyURL,
			}
		}
		out.OfferID = pr.OfferID
		out.PaidSats = pr.PaidSats
		out.PaidTxID = pr.PaidTxID
		out.VerifiedOffline = pr.VerifiedOffline
		out.RulesRootMatched = pr.RulesRootMatched
		return out
	}

	if len(in.Queries) > 0 {
		if len(in.Queries) > 32 {
			return nil, fmt.Errorf("adjudicate paid batch supports at most 32 queries (got %d)", len(in.Queries))
		}
		batchItems := make([]memory.QueryPaidOfferBatchItem, 0, len(in.Queries))
		for _, q := range in.Queries {
			qFacts := q.QueryFacts
			if len(qFacts) == 0 && len(in.QueryFacts) > 0 {
				qFacts = in.QueryFacts
			}
			batchItems = append(batchItems, memory.QueryPaidOfferBatchItem{
				QueryAtom:            q.QueryAtom,
				ProhibitionQueryAtom: q.ProhibitionQueryAtom,
				QueryFacts:           qFacts,
			})
		}
		batchCap := maxPrice
		if in.MaxPriceSats == 0 {
			batchCap = maxPrice * uint64(len(batchItems))
		}
		br, err := tb.mem.QueryPaidHubOfferBatch(ctx, memory.QueryPaidOfferBatchInput{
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
			"ledger":           br.Shard,
			"count":            len(results),
			"totalPaidSats":    br.TotalPaidSats,
			"paidTxid":         br.PaidTxID,
			"idempotentReplay": br.IdempotentReplay,
			"results":          results,
			"truthNote":        reasoning.TruthNote,
		}, nil
	}

	pr, err := tb.mem.QueryPaidHubOffer(ctx, memory.QueryPaidOfferInput{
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
	exportBundle := in.IncludeBundle
	auth, hasAuth := CallerAuthFromContext(ctx)
	isDelegated := hasAuth && isDelegatedBRC104Agent(auth)

	if len(in.Queries) > 0 {
		batchQueries := make([]memory.AdjudicateBatchQuery, 0, len(in.Queries))
		for _, q := range in.Queries {
			qFacts := q.QueryFacts
			if len(qFacts) == 0 && len(in.QueryFacts) > 0 {
				qFacts = in.QueryFacts
			}
			batchQueries = append(batchQueries, memory.AdjudicateBatchQuery{
				QueryAtom:            q.QueryAtom,
				ProhibitionQueryAtom: q.ProhibitionQueryAtom,
				QueryFacts:           qFacts,
				PolicyAction:         q.PolicyAction,
				PolicyResource:       q.PolicyResource,
				ContextAttrs:         q.ContextAttrs,
				ILangJudgeBlock:      q.ILangJudgeBlock,
				ILangVectorBPS:       q.ILangVectorBPS,
				PresentationPlan:     q.PresentationPlan,
			})
		}
		batchExportBundle := false
		batchIn := memory.AdjudicateBatchInput{
			Shard:            in.Ledger,
			Queries:          batchQueries,
			KeyRing:          kr,
			MaxTier:          in.MaxTier,
			AtAnchor:         in.AtAnchor,
			PolicyPrincipal:  in.PolicyPrincipal,
			ContextAttrs:     in.ContextAttrs,
			Delegations:      in.Delegations,
			ConsensusTimeMS:  in.ConsensusTimeMS,
			MaxDisclosedTier: in.MaxDisclosedTier,
			ExportBundle:     &batchExportBundle,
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
		for _, item := range res.Results {
			compact = append(compact, compactAdjudicateResult(item, false))
		}
		return MCPAdjudicateBatchCompactResult{
			Ledger:        res.Ledger,
			Count:         res.Count,
			MaxTier:       res.MaxTier,
			ClearanceRoot: res.ClearanceRoot,
			AnchorTxID:    res.AnchorTxID,
			Results:       compact,
			TruthNote:     res.TruthNote,
		}, nil
	}

	adjIn := memory.AdjudicateInput{
		Shard:                in.Ledger,
		QueryAtom:            in.QueryAtom,
		ProhibitionQueryAtom: in.ProhibitionQueryAtom,
		QueryFacts:           in.QueryFacts,
		KeyRing:              kr,
		MaxTier:              in.MaxTier,
		AtAnchor:             in.AtAnchor,
		PolicyPrincipal:      in.PolicyPrincipal,
		PolicyAction:         in.PolicyAction,
		PolicyResource:       in.PolicyResource,
		ContextAttrs:         in.ContextAttrs,
		ILangJudgeBlock:      in.ILangJudgeBlock,
		ILangVectorBPS:       in.ILangVectorBPS,
		PresentationPlan:     in.PresentationPlan,
		Delegations:          in.Delegations,
		ConsensusTimeMS:      in.ConsensusTimeMS,
		MaxDisclosedTier:     in.MaxDisclosedTier,
		ExportBundle:         &exportBundle,
	}
	if isDelegated {
		adjIn.RequireExplicitKeyRing = true
		adjIn.AuthenticatedCallerPubHex = auth.CallerPubHex
	}
	res, err := tb.mem.Adjudicate(ctx, adjIn)
	if err != nil || in.IncludeBundle {
		return res, err
	}
	return compactAdjudicateResult(res, true), nil
}

const maxVerifyLawBookZipBytes = 16 << 20 // 16 MiB local .zip verification cap

func loadLawBookZipBytesForVerify(ctx context.Context, in MCPVerifyJudgeInput) ([]byte, error) {
	if raw := strings.TrimSpace(in.LawBookZipBase64); raw != "" {
		zipBytes, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid lawBookZipBase64: %w", err)
		}
		return zipBytes, nil
	}
	rawPath := strings.TrimSpace(in.LawBookZipPath)
	if rawPath == "" {
		return nil, errors.New("verify action=lawbook requires lawBookZipBase64 or lawBookZipPath")
	}
	if err := requireOperatorForJudgeTool(ctx, "verify(lawBookZipPath)"); err != nil {
		return nil, err
	}
	cleanPath := filepath.Clean(rawPath)
	if !strings.EqualFold(filepath.Ext(cleanPath), ".zip") {
		return nil, fmt.Errorf("verify lawBookZipPath must point to a .zip file (got %q)", filepath.Base(cleanPath))
	}
	f, err := os.Open(cleanPath) //nolint:gosec // operator-authenticated local Law Book .zip verification path
	if err != nil {
		return nil, fmt.Errorf("open lawBookZipPath %q: %w", cleanPath, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat lawBookZipPath %q: %w", cleanPath, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("lawBookZipPath %q must be a regular file", cleanPath)
	}
	if st.Size() > maxVerifyLawBookZipBytes {
		return nil, fmt.Errorf("lawBookZipPath %q exceeds %d MiB cap", cleanPath, maxVerifyLawBookZipBytes>>20)
	}
	zipBytes, err := io.ReadAll(io.LimitReader(f, maxVerifyLawBookZipBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read lawBookZipPath %q: %w", cleanPath, err)
	}
	if len(zipBytes) > maxVerifyLawBookZipBytes {
		return nil, fmt.Errorf("lawBookZipPath %q exceeds %d MiB cap", cleanPath, maxVerifyLawBookZipBytes>>20)
	}
	return zipBytes, nil
}

func (tb *Toolbox) ExecVerifyJudge(ctx context.Context, in MCPVerifyJudgeInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if act == "" {
		switch {
		case strings.TrimSpace(in.LawBookZipBase64) != "" || strings.TrimSpace(in.LawBookZipPath) != "":
			act = "lawbook"
		case len(in.InstanceDAG) > 0 && string(in.InstanceDAG) != "null":
			act = "instance_dag"
		case len(in.Bundle) > 0 && string(in.Bundle) != "null":
			act = "bundle"
		default:
			act = "token"
		}
	}
	switch act {
	case "instance_dag":
		if len(in.InstanceDAG) == 0 || string(in.InstanceDAG) == "null" {
			return nil, errors.New("verify action=instance_dag requires instanceDag")
		}
		var b verifycore.InstanceDAGBundle
		if err := json.Unmarshal(in.InstanceDAG, &b); err != nil {
			return nil, fmt.Errorf("invalid InstanceDAGBundle JSON: %w", err)
		}
		verifyReason := ""
		if vErr := verifycore.VerifyInstanceDAGSigned(&b); vErr != nil {
			verifyReason = vErr.Error()
		}
		if verifyReason != "" {
			return map[string]any{"ok": false, "verdict": "red", "reason": verifyReason}, nil
		}
		return map[string]any{"ok": true, "verdict": "green", "shard": b.Shard, "headMmrRoot": b.HeadMMRRoot, "vertexCount": len(b.Vertices)}, nil
	case "lawbook":
		zipBytes, err := loadLawBookZipBytesForVerify(ctx, in)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.QueryAtom) != "" {
			return verifycore.ReplayQueryAgainstLawBookZip(zipBytes, in.QueryAtom, in.ExpectedIssuerPubHex)
		}
		return verifycore.VerifyLawBookZip(zipBytes, in.ExpectedIssuerPubHex)
	case "bundle":
		if len(in.Bundle) == 0 || string(in.Bundle) == "null" {
			return nil, errors.New("verify action=bundle requires bundle")
		}
		var b verifycore.AuditBundle
		if err := json.Unmarshal(in.Bundle, &b); err != nil {
			return nil, fmt.Errorf("invalid AuditBundle JSON: %w", err)
		}
		dkr, err := decodeOptionalKeyRing(in.DisclosureKeyRing)
		if err != nil {
			return nil, err
		}
		var dman map[string]*lattice.Manifest
		if dkr != nil && b.Adjudication != nil && b.Adjudication.Shard != "" {
			dman, _ = tb.mem.BuildGGMManifests(ctx, b.Adjudication.Shard)
		}
		return verifycore.VerifyAuditBundle(ctx, &b, verifycore.AuditVerifyOptions{
			OfflineStructural:   in.OfflineStructural,
			AllowUnanchored:     in.AllowUnanchored,
			DisclosureKeyRing:   dkr,
			DisclosureManifests: dman,
		})
	case "token":
		if len(in.Tokens) > 0 {
			if len(in.Tokens) > 32 {
				return nil, fmt.Errorf("verify tokens supports at most 32 tokens per call (got %d)", len(in.Tokens))
			}
			results := make([]any, 0, len(in.Tokens))
			allOK := true
			for _, tok := range in.Tokens {
				tok = strings.TrimSpace(tok)
				if tok == "" {
					continue
				}
				res, err := tb.verifyReceiptTokenWithCompanion(ctx, tok)
				if err != nil {
					allOK = false
					results = append(results, map[string]any{"token": tok, "ok": false, "error": err.Error()})
					continue
				}
				if !res.OK {
					allOK = false
				}
				results = append(results, res)
			}
			return map[string]any{"ok": allOK, "count": len(results), "results": results}, nil
		}
		if strings.TrimSpace(in.Token) == "" {
			return nil, errors.New("verify action=token requires token or tokens")
		}
		return tb.verifyReceiptTokenWithCompanion(ctx, in.Token)
	default:
		return nil, fmt.Errorf("unsupported verify action %q (expected bundle|token|lawbook)", act)
	}
}

func (tb *Toolbox) SetCompanionVerifier(fn func(ctx context.Context, tok string) *memory.ReceiptVerification) {
	tb.mu.Lock()
	tb.companionVerify = fn
	tb.mu.Unlock()
}

func (tb *Toolbox) verifyReceiptTokenWithCompanion(ctx context.Context, token string) (*memory.ReceiptVerification, error) {
	tok := strings.TrimSpace(token)
	res, err := tb.mem.VerifyReceipt(ctx, tok)
	if err == nil && res != nil && res.OK {
		return res, nil
	}
	if strings.HasPrefix(tok, "nektarr1.") {
		tb.mu.RLock()
		compFn := tb.companionVerify
		tb.mu.RUnlock()
		if compFn != nil {
			if compVer := compFn(ctx, tok); compVer != nil && compVer.OK {
				return compVer, nil
			}
		}
	}
	return res, err
}

func (tb *Toolbox) ExecLedger(ctx context.Context, in MCPLedgerInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	// BRC-179 §11: enforce per-action ledger capability BEFORE auth or execution (so e.g.
	// `anchor` / `automaton_deploy` / `issue_keyring` are blocked fail-closed under strict-readonly).
	if err := tb.EnforceCapability(capmanifest.LedgerActionCapability(act)); err != nil {
		return nil, err
	}
	sh := strings.TrimSpace(in.Ledger)
	if sh == "" {
		sh = "default"
	}
	if auth, ok := CallerAuthFromContext(ctx); ok && isDelegatedBRC104Agent(auth) {
		if act != "instance_dag" && act != "schema" {
			return nil, fmt.Errorf("ERR_OPERATOR_REQUIRED: ledger action=%q requires operator authentication", act)
		}
		kr, err := decodeOptionalKeyRingMap(in.KeyRing)
		if err != nil {
			return nil, err
		}
		if err := tb.mem.VerifyActiveKeyRingForCaller(ctx, kr, auth.CallerPubHex); err != nil {
			return nil, err
		}
		if act == "schema" {
			return tb.mem.GetLawBookSchema(ctx, sh, nil, kr)
		}
		return tb.mem.InstanceDAGWithOptions(ctx, sh, memory.InstanceDAGOptions{
			Predicates: in.Predicates,
			KeyRing:    kr,
		}, CallerContextFor(ctx, policy.Principal{}).Principal)
	}
	switch act {
	case "list":
		shards, err := tb.mem.DB().ListShards()
		if err != nil {
			return nil, err
		}
		userShards := make([]string, 0, len(shards))
		for _, s := range shards {
			if strings.HasPrefix(s, "__") {
				continue
			}
			userShards = append(userShards, s)
		}
		sort.Strings(userShards)
		return map[string]any{
			"ok":        true,
			"count":     len(userShards),
			"rulebooks": userShards,
			"shards":    userShards,
		}, nil
	case "schema":
		kr, err := decodeOptionalKeyRingMap(in.KeyRing)
		if err != nil {
			return nil, err
		}
		return tb.mem.GetLawBookSchema(ctx, sh, in.MaxTier, kr)
	case "", "state":
		st, err := tb.mem.GetLawBookState(sh)
		if err != nil {
			return nil, err
		}
		if !in.IncludeTransitions && !in.IncludeRules {
			return st, nil
		}
		out := map[string]any{"state": st}
		if in.IncludeRules {
			kr, err := decodeOptionalKeyRingMap(in.KeyRing)
			if err != nil {
				return nil, err
			}
			if sc, sErr := tb.mem.GetLawBookSchema(ctx, sh, in.MaxTier, kr); sErr == nil && sc != nil {
				out["schema"] = sc
			}
		}
		if in.IncludeTransitions {
			trs, _ := tb.mem.ListAdjudicationTransitions(sh)
			out["transitionCount"] = len(trs)
			out["transitions"] = trs
		}
		return out, nil
	case "transitions":
		trs, err := tb.mem.ListAdjudicationTransitions(sh)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ledger": sh, "count": len(trs), "transitions": trs}, nil
	case "anchor":
		if in.Async {
			go func(shardName string) {
				if _, aErr := tb.mem.AnchorShardDedup(context.Background(), shardName); aErr != nil {
					log.Printf("nektar: async ledger anchor %q: %v", shardName, aErr)
				}
			}(sh)
			out := map[string]any{"ok": true, "ledger": sh, "status": "anchor_queued"}
			if st, sErr := tb.mem.GetLawBookState(sh); sErr == nil {
				out["state"] = st
			}
			if in.IncludeTransitions {
				if trs, tErr := tb.mem.ListAdjudicationTransitions(sh); tErr == nil {
					out["transitionCount"] = len(trs)
					out["transitions"] = trs
				}
			}
			return out, nil
		}
		batch, err := tb.mem.AnchorShardDedup(ctx, sh)
		if err != nil {
			return nil, err
		}
		out := map[string]any{
			"ok":         true,
			"ledger":     sh,
			"anchorTxid": batch.TxID,
			"batchN":     batch.N,
			"anchor":     batch,
		}
		if st, sErr := tb.mem.GetLawBookState(sh); sErr == nil {
			out["state"] = st
		}
		if in.IncludeTransitions {
			if trs, tErr := tb.mem.ListAdjudicationTransitions(sh); tErr == nil {
				out["transitionCount"] = len(trs)
				out["transitions"] = trs
			}
		}
		return out, nil
	case "export_zip":
		kr, err := decodeOptionalKeyRingMap(in.KeyRing)
		if err != nil {
			return nil, err
		}
		zipBytes, man, err := tb.mem.ExportLawBookZip(ctx, sh, kr)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"manifest":      man,
			"zipBase64":     base64.StdEncoding.EncodeToString(zipBytes),
			"archiveBytes":  len(zipBytes),
		}, nil
	case "instance_dag":
		kr, err := decodeOptionalKeyRingMap(in.KeyRing)
		if err != nil {
			return nil, err
		}
		return tb.mem.InstanceDAGWithOptions(ctx, sh, memory.InstanceDAGOptions{
			Predicates: in.Predicates,
			KeyRing:    kr,
		}, policy.Principal{})
	case "issue_keyring":
		if in.KeyRingReq == nil {
			return nil, errors.New("ledger action=issue_keyring requires keyRingRequest")
		}
		req := *in.KeyRingReq
		if len(req.Grants) == 0 {
			req.Grants = []lattice.KeyRingGrantRequest{{Shard: sh}}
		} else {
			grants := make([]lattice.KeyRingGrantRequest, len(req.Grants))
			copy(grants, req.Grants)
			for i := range grants {
				if strings.TrimSpace(grants[i].Shard) == "" {
					grants[i].Shard = sh
				}
			}
			req.Grants = grants
		}
		return tb.mem.IssueKeyRing(ctx, req)
	case "rotate_epoch":
		ep, err := tb.mem.RotateLatticeEpoch(sh)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ledger": sh, "epoch": ep}, nil
	case "get_domains":
		return map[string]any{"ledger": sh, "edges": tb.mem.DomainHierarchy(sh)}, nil
	case "set_domains":
		if err := tb.mem.SetDomainHierarchy(sh, in.DomainEdges); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "ledger": sh, "edges": tb.mem.DomainHierarchy(sh)}, nil
	case "set_counterparty":
		if err := tb.mem.SetCounterpartyPub(sh, in.CounterpartyPubHex); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "ledger": sh, "counterpartyPubHex": strings.ToLower(strings.TrimSpace(in.CounterpartyPubHex))}, nil
	case "automaton_deploy":
		if in.DeploySpec == nil {
			return nil, errors.New("ledger action=automaton_deploy requires deploySpec")
		}
		return tb.mem.DeployAutomaton(ctx, *in.DeploySpec)
	case "automaton_step":
		if in.StepSpec == nil {
			return nil, errors.New("ledger action=automaton_step requires stepSpec")
		}
		return tb.mem.StepAutomatonWithVerdict(ctx, *in.StepSpec)
	case "automaton_halt":
		return tb.mem.HaltAutomaton(ctx, in.AutomatonID)
	case "automaton_get":
		return tb.mem.GetAutomaton(in.AutomatonID)
	case "publish_offer":
		hubURL := strings.TrimSpace(in.HubURL)
		if hubURL == "" {
			hubURL = tb.defaultPrimaryHubURL()
		}
		offer, err := tb.mem.BuildAndPublishServiceOffer(ctx, memory.PublishServiceOfferInput{
			HubURL:           hubURL,
			OfferID:          in.OfferID,
			Shard:            sh,
			Title:            in.Title,
			Summary:          in.Summary,
			Category:         in.Category,
			AdjudicateURL:    in.AdjudicateURL,
			Tunnel:           in.Tunnel,
			MaxPublicTier:    in.MaxPublicTier,
			VerdictPriceSats: in.VerdictPriceSats,
			ABoxMode:         in.ABoxMode,
			TTLSeconds:       in.TTLSeconds,
			ExpectedOutcomes: in.ExpectedOutcomes,
			Lang:             in.Lang,
		})
		if err != nil {
			return nil, err
		}
		if offer.TunnelMode && hubURL != "" {
			tb.triggerOfferTunnel(hubURL)
		}
		return offer, nil
	case "deploy_rulebook":
		return tb.execDeployRulebookAtomic(ctx, sh, in)
	case "discover_offers":
		hubs := []string{}
		if u := strings.TrimSpace(in.HubURL); u != "" {
			hubs = append(hubs, u)
		} else {
			hubs = tb.defaultHubTargets()
		}
		offers := tb.mem.DiscoverHubOffers(ctx, hubs)
		if wantID := strings.ToLower(strings.TrimSpace(in.OfferID)); wantID != "" {
			filtered := make([]memory.HubDiscoveredOffer, 0, 1)
			for _, off := range offers {
				if strings.ToLower(strings.TrimSpace(off.Offer.ID)) == wantID {
					filtered = append(filtered, off)
				}
			}
			offers = filtered
		}
		return map[string]any{
			"hubs":             hubs,
			"count":            len(offers),
			"manifestIncluded": true,
			"offers":           offers,
		}, nil
	case "offer_manifest":
		hubURL := strings.TrimSpace(in.HubURL)
		if hubURL == "" {
			hubURL = tb.defaultPrimaryHubURL()
		}
		return tb.mem.FetchHubOfferManifest(ctx, hubURL, in.OfferID)
	case "revoke_offer":
		hubURL := strings.TrimSpace(in.HubURL)
		if hubURL == "" {
			hubURL = tb.defaultPrimaryHubURL()
		}
		if err := tb.mem.RevokeServiceOfferOnHub(ctx, hubURL, in.OfferID, sh); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "offerId": in.OfferID, "ledger": sh, "status": "revoked"}, nil
	default:
		return nil, fmt.Errorf("unsupported ledger action %q", act)
	}
}

// execDeployRulebookAtomic pre-validates EVERY fact atom and rule clause (syntax, determinism,
// L0 prohibition monotonicity, and joint stratification across all tiers) strictly in memory
// BEFORE writing a single record to SQLite, then commits facts, rules, optional Hub offer
// (with auto reverse-tunnel when tunnel=true or adjudicateUrl==""), and optional BSV anchor in 1 call.
func (tb *Toolbox) execDeployRulebookAtomic(ctx context.Context, shard string, in MCPLedgerInput) (any, error) {
	if err := requireOperatorForJudgeTool(ctx, "ledger"); err != nil {
		return nil, err
	}
	if len(in.FactEntries) == 0 && len(in.RuleEntries) == 0 {
		return nil, errors.New("deploy_rulebook requires at least one entry in factEntries or ruleEntries")
	}
	if len(in.FactEntries) > 32 || len(in.RuleEntries) > 32 {
		return nil, errors.New("deploy_rulebook supports at most 32 factEntries and 32 ruleEntries")
	}
	if err := memory.ValidateShardName(shard, false); err != nil {
		return nil, err
	}

	// Phase 1: Pure in-memory pre-validation of ALL factEntries and ALL ruleEntries (fail closed, zero partial writes!).
	for i, fe := range in.FactEntries {
		if fe.Tier < 0 || fe.Tier > 100 {
			return nil, fmt.Errorf("deploy_rulebook pre-validation failed: factEntries[%d].tier %d out of range [0..100]", i, fe.Tier)
		}
		if len(fe.Atoms) == 0 && len(fe.Assertions) == 0 && strings.TrimSpace(fe.ILangSource) == "" {
			return nil, fmt.Errorf("deploy_rulebook pre-validation failed: factEntries[%d] has no atoms/assertions", i)
		}
		for j, rawAtom := range fe.Atoms {
			clean := strings.TrimSpace(rawAtom)
			if clean == "" {
				continue
			}
			if _, ok := reasoning.ParseGroundFact(clean); !ok {
				return nil, fmt.Errorf("deploy_rulebook pre-validation failed: factEntries[%d].atoms[%d] is not a strict ground Mangle atom (%q)", i, j, clean)
			}
		}
	}

	preRulesByTier := make(map[int][]string)
	for i, re := range in.RuleEntries {
		if re.Tier < 0 || re.Tier > 100 {
			return nil, fmt.Errorf("deploy_rulebook pre-validation failed: ruleEntries[%d].tier %d out of range [0..100]", i, re.Tier)
		}
		if strings.EqualFold(strings.TrimSpace(re.Kind), "policy") {
			continue
		}
		rawClauses := append([]string(nil), re.Rules...)
		for _, ax := range re.Axioms {
			compiled, err := reasoning.CompileAxiom(ax)
			if err != nil {
				return nil, fmt.Errorf("deploy_rulebook pre-validation failed: ruleEntries[%d] axiom: %w", i, err)
			}
			rawClauses = append(rawClauses, compiled...)
		}
		if len(rawClauses) == 0 && strings.TrimSpace(re.ILangSource) == "" {
			return nil, fmt.Errorf("deploy_rulebook pre-validation failed: ruleEntries[%d] has no rules", i)
		}
		if len(rawClauses) > 0 {
			normClauses := make([]string, 0, len(rawClauses))
			for j, rc := range rawClauses {
				c := strings.TrimSpace(rc)
				if c == "" {
					continue
				}
				if !strings.HasSuffix(c, ".") {
					c += "."
				}
				if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{re.Tier: {c}}); err != nil {
					return nil, fmt.Errorf("deploy_rulebook pre-validation failed: ruleEntries[%d].rules[%d] invalid (%q): %w", i, j, rc, err)
				}
				normClauses = append(normClauses, c)
			}
			if err := reasoning.ValidateLatticeMonotonicity(re.Tier, nil, normClauses); err != nil {
				return nil, fmt.Errorf("deploy_rulebook pre-validation failed: ruleEntries[%d] monotonicity violation: %w", i, err)
			}
			preRulesByTier[re.Tier] = append(preRulesByTier[re.Tier], normClauses...)
		}
	}
	if len(preRulesByTier) > 0 {
		if _, err := reasoning.CompileTieredRulesDAG(preRulesByTier); err != nil {
			return nil, fmt.Errorf("deploy_rulebook pre-validation failed: joint stratification/compilation error: %w", err)
		}
	}

	// Phase 2: Commit validated facts & rules.
	factCommits := make([]*memory.LawBookCommitResult, 0, len(in.FactEntries))
	for i, fe := range in.FactEntries {
		res, err := tb.mem.AssertFact(ctx, memory.AssertFactInput{
			Shard:       shard,
			Tier:        fe.Tier,
			Domain:      fe.Domain,
			Path:        fe.Path,
			Atoms:       fe.Atoms,
			Assertions:  fe.Assertions,
			ILangSource: fe.ILangSource,
			Annotation:  fe.Annotation,
			Refines:     fe.Refines,
			CodePins:    fe.CodePins,
		})
		if err != nil {
			return nil, fmt.Errorf("deploy_rulebook factEntries[%d]: %w", i, err)
		}
		factCommits = append(factCommits, res)
	}

	ruleCommits := make([]any, 0, len(in.RuleEntries))
	for i, re := range in.RuleEntries {
		if strings.EqualFold(strings.TrimSpace(re.Kind), "policy") {
			dag, err := tb.mem.CommitPolicy(ctx, memory.CommitPolicyInput{
				Name:        re.Name,
				Rules:       re.Rules,
				ILangSource: re.ILangSource,
				Merge:       re.Merge,
			})
			if err != nil {
				return nil, fmt.Errorf("deploy_rulebook ruleEntries[%d] policy: %w", i, err)
			}
			ruleCommits = append(ruleCommits, map[string]any{"kind": "policy", "policyRoot": dag.RootHex(), "ruleCount": len(dag.Rules())})
			continue
		}
		res, err := tb.mem.CommitRules(ctx, memory.CommitRulesInput{
			Shard:       shard,
			Tier:        re.Tier,
			Domain:      re.Domain,
			Path:        re.Path,
			Rules:       re.Rules,
			Axioms:      re.Axioms,
			ILangSource: re.ILangSource,
			Refines:     re.Refines,
			CodePins:    re.CodePins,
		})
		if err != nil {
			return nil, fmt.Errorf("deploy_rulebook ruleEntries[%d]: %w", i, err)
		}
		ruleCommits = append(ruleCommits, res)
	}

	out := map[string]any{
		"ok":          true,
		"ledger":      shard,
		"factCommits": factCommits,
		"ruleCommits": ruleCommits,
	}
	if st, sErr := tb.mem.GetLawBookState(shard); sErr == nil && st != nil {
		out["state"] = st
	}

	// Phase 3 (optional): Publish Hub offer & auto-open reverse-tunnel when requested.
	if in.PublishOffer || (strings.TrimSpace(in.HubURL) != "" && in.VerdictPriceSats > 0) {
		hubURL := strings.TrimSpace(in.HubURL)
		if hubURL == "" {
			hubURL = tb.defaultPrimaryHubURL()
		}
		offer, err := tb.mem.BuildAndPublishServiceOffer(ctx, memory.PublishServiceOfferInput{
			HubURL:           hubURL,
			OfferID:          in.OfferID,
			Shard:            shard,
			Title:            in.Title,
			Summary:          in.Summary,
			Category:         in.Category,
			AdjudicateURL:    in.AdjudicateURL,
			Tunnel:           in.Tunnel,
			MaxPublicTier:    in.MaxPublicTier,
			VerdictPriceSats: in.VerdictPriceSats,
			ABoxMode:         in.ABoxMode,
			TTLSeconds:       in.TTLSeconds,
			ExpectedOutcomes: in.ExpectedOutcomes,
			Lang:             in.Lang,
		})
		if err != nil {
			return nil, fmt.Errorf("deploy_rulebook publish_offer: %w", err)
		}
		if offer.TunnelMode && hubURL != "" {
			tb.triggerOfferTunnel(hubURL)
		}
		out["offer"] = offer
	}

	// Phase 4 (optional): Anchor shard on BSV without discarding already-committed facts/rules
	// or breaching MCP client tool timeouts (~30s) when a sponsor Hub is slow or temporarily unfunded.
	if in.AnchorAfter {
		tb.execDeployRulebookAnchor(ctx, shard, in.Async, out)
	}
	return out, nil
}

var deployRulebookSyncAnchorTimeout = 22 * time.Second

func (tb *Toolbox) launchDetachedAnchor(parent context.Context, shard string) {
	go func(base context.Context, shardName string) {
		bgCtx, cancel := context.WithTimeout(context.WithoutCancel(base), 60*time.Second)
		defer cancel()
		if _, aErr := tb.mem.AnchorShardDedup(bgCtx, shardName); aErr != nil {
			log.Printf("nektar: detached anchor %q: %v", shardName, aErr)
		}
	}(parent, shard)
}

func (tb *Toolbox) execDeployRulebookAnchor(ctx context.Context, shard string, async bool, out map[string]any) {
	if async {
		tb.launchDetachedAnchor(ctx, shard)
		out["anchorStatus"] = "anchor_queued"
		out["anchorQueued"] = true
		return
	}
	aCtx, cancel := context.WithTimeout(ctx, deployRulebookSyncAnchorTimeout)
	defer cancel()
	batch, err := tb.mem.AnchorShardDedup(aCtx, shard)
	switch {
	case err == nil && batch != nil:
		out["anchorStatus"] = "anchored"
		out["anchorTxid"] = batch.TxID
		out["batchN"] = batch.N
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil:
		tb.launchDetachedAnchor(ctx, shard)
		out["anchorStatus"] = "anchor_pending_background"
		out["anchorQueued"] = true
		out["honestyNote"] = "Facts and rules were committed locally; BSV anchoring exceeded the sync window and continues in the background (receipts remain local_signed/amber until anchored)."
	case err != nil:
		out["anchorStatus"] = "anchor_failed"
		out["anchorError"] = err.Error()
		out["honestyNote"] = "Facts and rules were committed locally, but BSV anchoring failed; receipts remain local_signed/amber until anchored."
	}
}

func (tb *Toolbox) ExecStore(ctx context.Context, in MCPStoreInput) (any, error) {
	if err := requireOperatorForJudgeTool(ctx, "store"); err != nil {
		return nil, err
	}
	if tb.verdictStore == nil {
		return nil, errors.New("verdictstore is not initialized")
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "", "config":
		return tb.verdictStore.ConfigSnapshot(), nil
	case "catalog":
		items, err := tb.verdictStore.ListCatalog()
		if err != nil {
			return nil, err
		}
		return map[string]any{"count": len(items), "listings": items}, nil
	case "publish":
		return tb.verdictStore.PublishLawBook(ctx, verdictstore.PublishLawBookInput{
			Shard:       in.Ledger,
			Title:       in.Title,
			Description: in.Description,
			PriceSats:   in.PriceSats,
		})
	case "order":
		return tb.verdictStore.CreateOrder(ctx, verdictstore.CreateOrderInput{
			ListingID:   in.ListingID,
			BuyerPubHex: in.BuyerPubHex,
		})
	case "complete":
		res, err := tb.verdictStore.CompleteOrderAndUnlock(ctx, verdictstore.CompleteOrderInput{
			OrderID:       in.OrderID,
			SettlementRef: in.SettlementRef,
			CheckoutToken: in.CheckoutToken,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"order":          res.Order,
			"releasedKeyHex": res.ReleasedKeyHex,
			"verified":       res.Verified,
			"zipBase64":      base64.StdEncoding.EncodeToString(res.ZipBytes),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported store action %q (expected config|catalog|publish|order|complete)", in.Action)
	}
}

func (tb *Toolbox) callAssertFactTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecAssertFact)
}

func (tb *Toolbox) callCommitRuleTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecCommitRule)
}

func (tb *Toolbox) callAdjudicateTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecAdjudicate)
}

func (tb *Toolbox) callLedgerTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecLedger)
}

func (tb *Toolbox) callStoreTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecStore)
}
