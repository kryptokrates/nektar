package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// --- 5 Glass Wall Robot Judge Governor MCP Tools (`judge` default profile) ---

type MCPAssertFactInput struct {
	Ledger     string                    `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	Tier       int                       `json:"tier,omitempty" jsonschema:"CLKA clearance tier (0=public/prohibitions, 25=standard, 80=restricted)"`
	Domain     string                    `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: default)"`
	Atoms      []string                  `json:"atoms,omitempty" jsonschema:"Strict ground Mangle Datalog atoms (raw prose is rejected)"`
	Assertions []core.CanonicalAssertion `json:"assertions,omitempty" jsonschema:"Typed CanonicalAssertions validated against predicate_schema/3"`
	Annotation string                    `json:"annotation,omitempty" jsonschema:"Non-executable human display note (never fed to Mangle)"`
	Anchor     bool                      `json:"anchor,omitempty" jsonschema:"Anchor immediately on BSV NektarAnchor"`
}

type MCPCommitRuleInput struct {
	Ledger string   `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	Kind   string   `json:"kind,omitempty" jsonschema:"rules (default: tier-sealed Horn clauses) | policy (v2 PolicyDAG)"`
	Tier   int      `json:"tier,omitempty" jsonschema:"CLKA clearance tier for Horn clauses (0..100)"`
	Domain string   `json:"domain,omitempty" jsonschema:"CLKA domain scope (default: default)"`
	Name   string   `json:"name,omitempty" jsonschema:"Optional PolicyDAG name when kind=policy"`
	Rules  []string `json:"rules" jsonschema:"Stratified Mangle Horn clauses or PolicyDAG permit/forbid rules"`
	Anchor bool     `json:"anchor,omitempty" jsonschema:"Anchor immediately on BSV"`
}

type MCPAdjudicateInput struct {
	Ledger               string                   `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	QueryAtom            string                   `json:"queryAtom" jsonschema:"Strict ground Mangle query atom to prove or refute"`
	ProhibitionQueryAtom string                   `json:"prohibitionQueryAtom,omitempty" jsonschema:"Optional formal prohibition query atom producing DENIED proof"`
	KeyRing              json.RawMessage          `json:"keyRing,omitempty" jsonschema:"Optional signed GGM KeyRing JSON object bounding decryption mathematically"`
	AtAnchor             *int64                   `json:"atAnchor,omitempty" jsonschema:"Optional historical anchor batch N for deterministic time-travel replay"`
	PolicyPrincipal      *policy.Principal        `json:"policyPrincipal,omitempty" jsonschema:"Optional PolicyDAG principal"`
	PolicyAction         string                   `json:"policyAction,omitempty" jsonschema:"Optional PolicyDAG action"`
	PolicyResource       *policy.Resource         `json:"policyResource,omitempty" jsonschema:"Optional PolicyDAG resource"`
	ContextAttrs         map[string]string        `json:"contextAttrs,omitempty" jsonschema:"Optional PolicyDAG context attributes"`
	PresentationPlan     *render.PresentationPlan `json:"presentationPlan,omitempty" jsonschema:"Optional untrusted LLM PresentationPlan compiled safely via internal/render"`
	ConsensusTimeMS      int64                    `json:"consensusTimeMs,omitempty" jsonschema:"Optional consensus timestamp in unix ms"`
}

type MCPLedgerInput struct {
	Action      string                       `json:"action" jsonschema:"state|transitions|anchor|export_zip|issue_keyring|rotate_epoch|automaton_deploy|automaton_step|automaton_halt|automaton_get"`
	Ledger      string                       `json:"ledger,omitempty" jsonschema:"Target Law Book ledger/shard name (default: default)"`
	KeyRingReq  *lattice.KeyRingRequest      `json:"keyRingRequest,omitempty" jsonschema:"For action=issue_keyring"`
	KeyRing     json.RawMessage              `json:"keyRing,omitempty" jsonschema:"Optional KeyRing JSON object for action=export_zip"`
	AutomatonID string                       `json:"automatonId,omitempty" jsonschema:"For automaton_* actions"`
	DeploySpec  *memory.DeployAutomatonInput `json:"deploySpec,omitempty" jsonschema:"For action=automaton_deploy"`
	StepSpec    *memory.StepAutomatonInput   `json:"stepSpec,omitempty" jsonschema:"For action=automaton_step"`
}

type MCPVerifyJudgeInput struct {
	Action               string          `json:"action,omitempty" jsonschema:"bundle|token|lawbook (default: auto-detect)"`
	Token                string          `json:"token,omitempty" jsonschema:"nektarr1.* receipt token"`
	Bundle               json.RawMessage `json:"bundle,omitempty" jsonschema:"Standalone .receipt.json AuditBundle JSON object"`
	LawBookZipBase64     string          `json:"lawBookZipBase64,omitempty" jsonschema:"Base64-encoded signed .zip Law Book archive"`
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

func (tb *Toolbox) ExecAssertFact(ctx context.Context, in MCPAssertFactInput) (any, error) {
	return tb.mem.AssertFact(ctx, memory.AssertFactInput{
		Shard:      in.Ledger,
		Tier:       in.Tier,
		Domain:     in.Domain,
		Atoms:      in.Atoms,
		Assertions: in.Assertions,
		Annotation: in.Annotation,
		Anchor:     in.Anchor,
	})
}

func (tb *Toolbox) ExecCommitRule(ctx context.Context, in MCPCommitRuleInput) (any, error) {
	if strings.EqualFold(strings.TrimSpace(in.Kind), "policy") {
		dag, err := tb.mem.CommitPolicy(ctx, memory.CommitPolicyInput{
			Name:  in.Name,
			Rules: in.Rules,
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
		Shard:  in.Ledger,
		Tier:   in.Tier,
		Domain: in.Domain,
		Rules:  in.Rules,
		Anchor: in.Anchor,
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

func (tb *Toolbox) ExecAdjudicate(ctx context.Context, in MCPAdjudicateInput) (any, error) {
	kr, err := decodeOptionalKeyRing(in.KeyRing)
	if err != nil {
		return nil, err
	}
	return tb.mem.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:                in.Ledger,
		QueryAtom:            in.QueryAtom,
		ProhibitionQueryAtom: in.ProhibitionQueryAtom,
		KeyRing:              kr,
		AtAnchor:             in.AtAnchor,
		PolicyPrincipal:      in.PolicyPrincipal,
		PolicyAction:         in.PolicyAction,
		PolicyResource:       in.PolicyResource,
		ContextAttrs:         in.ContextAttrs,
		PresentationPlan:     in.PresentationPlan,
		ConsensusTimeMS:      in.ConsensusTimeMS,
	})
}

func (tb *Toolbox) ExecVerifyJudge(ctx context.Context, in MCPVerifyJudgeInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if act == "" {
		switch {
		case strings.TrimSpace(in.LawBookZipBase64) != "":
			act = "lawbook"
		case len(in.Bundle) > 0 && string(in.Bundle) != "null":
			act = "bundle"
		default:
			act = "token"
		}
	}
	switch act {
	case "lawbook":
		zipBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.LawBookZipBase64))
		if err != nil {
			return nil, fmt.Errorf("invalid lawBookZipBase64: %w", err)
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
		return verifycore.VerifyAuditBundle(ctx, &b, verifycore.AuditVerifyOptions{
			OfflineStructural: in.OfflineStructural,
			AllowUnanchored:   in.AllowUnanchored,
		})
	case "token":
		if strings.TrimSpace(in.Token) == "" {
			return nil, errors.New("verify action=token requires token")
		}
		return tb.mem.VerifyReceipt(ctx, in.Token)
	default:
		return nil, fmt.Errorf("unsupported verify action %q (expected bundle|token|lawbook)", act)
	}
}

func (tb *Toolbox) ExecLedger(ctx context.Context, in MCPLedgerInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	sh := strings.TrimSpace(in.Ledger)
	if sh == "" {
		sh = "default"
	}
	switch act {
	case "", "state":
		return tb.mem.GetLawBookState(sh)
	case "transitions":
		trs, err := tb.mem.ListAdjudicationTransitions(sh)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ledger": sh, "count": len(trs), "transitions": trs}, nil
	case "anchor":
		return tb.mem.AnchorShard(ctx, sh)
	case "export_zip":
		kr, err := decodeOptionalKeyRing(in.KeyRing)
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
	case "issue_keyring":
		if in.KeyRingReq == nil {
			return nil, errors.New("ledger action=issue_keyring requires keyRingRequest")
		}
		return tb.mem.IssueKeyRing(ctx, *in.KeyRingReq)
	case "rotate_epoch":
		ep, err := tb.mem.RotateLatticeEpoch(sh)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ledger": sh, "epoch": ep}, nil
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
	default:
		return nil, fmt.Errorf("unsupported ledger action %q", act)
	}
}

func (tb *Toolbox) ExecStore(ctx context.Context, in MCPStoreInput) (any, error) {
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
