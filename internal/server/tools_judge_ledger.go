package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"log"
	"sort"
	"strings"
	"time"
)

func (tb *Toolbox) ExecLedger(ctx context.Context, in MCPLedgerInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if err := tb.EnforceLedgerActionAllowed(act); err != nil {
		return nil, err
	}
	sh := resolveMCPLedger(in.Space, in.Ledger, in.Shard)
	if sh == "" {
		sh = "default"
	}
	auth, hasAuth := CallerAuthFromContext(ctx)
	if hasAuth && isExternalCapabilityOnlyCaller(auth) {
		if act != "instance_dag" && act != "schema" {
			return nil, fmt.Errorf("ERR_OPERATOR_REQUIRED: rules action=%q requires operator or docked local agent authentication", act)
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
		return tb.mem.InstanceDAGWithOptions(ctx, sh, judge.InstanceDAGOptions{
			Predicates: in.Predicates,
			KeyRing:    kr,
		}, CallerContextFor(ctx, policy.Principal{}).Principal)
	}
	isDocked := hasAuth && isDockedWorkingMemoryCaller(auth)
	if isDocked {
		switch act {
		case "anchor", "publish_offer", "revoke_offer", "issue_keyring", "rotate_epoch", "set_domains", "set_counterparty":
			return nil, fmt.Errorf("ERR_OPERATOR_REQUIRED: rules action=%q requires human CLI (`nektar`) or operator authentication (hint: docked agents can inspect Law Books, author user rules/facts in Public or Working Memory, and export scoped .zip snapshots)", act)
		}
		effMax, err := resolveJudgeMaxZoneCap(ctx, "", in.MaxTier)
		if err != nil {
			return nil, err
		}
		in.MaxTier = effMax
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
	case "status":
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
		polRoot := ""
		if dag := tb.mem.PolicyDAG(); dag != nil {
			polRoot = dag.RootHex()
		}
		return map[string]any{
			"ok":            true,
			"network":       tb.mem.Chain().Network(),
			"rulebookCount": len(userShards),
			"rulebooks":     userShards,
			"policyRoot":    polRoot,
			"truthNote":     reasoning.TruthNote,
		}, nil
	case "schema":
		kr, err := decodeOptionalKeyRingMap(in.KeyRing)
		if err != nil {
			return nil, err
		}
		if isDocked {
			if err := validateDockedKeyRingNoVault(kr); err != nil {
				return nil, err
			}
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
			if isDocked {
				if err := validateDockedKeyRingNoVault(kr); err != nil {
					return nil, err
				}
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
		if isDocked {
			if err := validateDockedKeyRingNoVault(kr); err != nil {
				return nil, err
			}
			if kr == nil {
				kr, err = tb.issueDockedWorkingMemoryExportKeyRing(ctx, sh)
				if err != nil {
					return nil, err
				}
			}
		}
		zipBytes, man, err := tb.mem.ExportLawBookZip(ctx, sh, kr)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"manifest":     man,
			"zipBase64":    base64.StdEncoding.EncodeToString(zipBytes),
			"archiveBytes": len(zipBytes),
		}, nil
	case "instance_dag":
		kr, err := decodeOptionalKeyRingMap(in.KeyRing)
		if err != nil {
			return nil, err
		}
		if isDocked {
			if err := validateDockedKeyRingNoVault(kr); err != nil {
				return nil, err
			}
			if kr == nil {
				kr, err = tb.issueDockedWorkingMemoryExportKeyRing(ctx, sh)
				if err != nil {
					return nil, err
				}
			}
		}
		return tb.mem.InstanceDAGWithOptions(ctx, sh, judge.InstanceDAGOptions{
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
		for _, g := range req.Grants {
			for _, t := range g.AllowedTiers {
				if t >= 80 || t < 0 {
					return nil, errors.New("handoff KeyRing cannot include Locked Vault tier (>= 80)")
				}
			}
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
	case "publish_offer":
		hubURL := strings.TrimSpace(in.HubURL)
		if hubURL == "" {
			hubURL = tb.defaultPrimaryHubURL()
		}
		offer, err := tb.mem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
			HubURL:            hubURL,
			OfferID:           in.OfferID,
			Shard:             sh,
			Title:             in.Title,
			Summary:           in.Summary,
			Category:          in.Category,
			AdjudicateURL:     in.AdjudicateURL,
			Tunnel:            in.Tunnel,
			MaxPublicTier:     in.MaxPublicTier,
			VerdictPriceSats:  in.VerdictPriceSats,
			ABoxMode:          in.ABoxMode,
			TTLSeconds:        in.TTLSeconds,
			ExpectedOutcomes:  in.ExpectedOutcomes,
			Lang:              in.Lang,
			AllowPublicMemory: in.AllowPublicMemory,
			MemorySpace:       in.MemorySpace,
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
			filtered := make([]judge.HubDiscoveredOffer, 0, 1)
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
	case "list_mounts":
		var mounts []judge.TrustedOfferMount
		if tb.mem != nil && tb.mem.OfferStore() != nil {
			mounts = tb.mem.OfferStore().ListMounts()
		}
		return map[string]any{"ok": true, "count": len(mounts), "mounts": mounts}, nil
	case "ask_mounted_oracle":
		return tb.execAskMountedOracle(ctx, askMountedOracleReq{
			HubURL:       in.HubURL,
			OfferID:      in.OfferID,
			Query:        in.Query,
			QueryAtom:    in.QueryAtom,
			QueryFacts:   in.QueryFacts,
			MaxPriceSats: in.MaxPriceSats,
		})
	default:
		return nil, fmt.Errorf("unsupported ledger action %q", act)
	}
}

// execDeployRulebookAtomic pre-validates EVERY fact atom and rule clause (syntax, determinism,
// L0 prohibition monotonicity, and joint stratification across all tiers) strictly in memory
// BEFORE writing a single record to SQLite, then commits facts, rules, optional Hub offer
// (with auto reverse-tunnel when tunnel=true or adjudicateUrl==""), and optional BSV anchor in 1 call.
func (tb *Toolbox) execDeployRulebookAtomic(ctx context.Context, shard string, in MCPLedgerInput) (any, error) {
	if auth, ok := CallerAuthFromContext(ctx); ok && isDockedWorkingMemoryCaller(auth) {
		if in.PublishOffer || in.AnchorAfter || in.VerdictPriceSats > 0 {
			return nil, errors.New("ERR_OPERATOR_REQUIRED: publishing Live Oracles or manual on-chain spend anchoring requires human CLI (`nektar`) or operator authentication")
		}
	}
	if len(in.FactEntries) == 0 && len(in.RuleEntries) == 0 {
		return nil, errors.New("deploy_rulebook requires at least one entry in factEntries or ruleEntries")
	}
	if len(in.FactEntries) > 32 || len(in.RuleEntries) > 32 {
		return nil, errors.New("deploy_rulebook supports at most 32 factEntries and 32 ruleEntries")
	}
	if err := judge.ValidateShardName(shard, false); err != nil {
		return nil, err
	}

	// Phase 1: Pure in-memory pre-validation of ALL factEntries and ALL ruleEntries (fail closed, zero partial writes!).
	for i := range in.FactEntries {
		et, zErr := resolveJudgeZoneToTier(in.FactEntries[i].Zone, in.FactEntries[i].Tier)
		if zErr != nil {
			return nil, fmt.Errorf("deploy_rulebook factEntries[%d]: %w", i, zErr)
		}
		if wErr := enforceJudgeWriteAccess(ctx, "rules(deploy_rulebook)", shard, et, "facts", in.AnchorAfter); wErr != nil {
			return nil, wErr
		}
		in.FactEntries[i].Tier = et
	}
	for i := range in.RuleEntries {
		et, zErr := resolveJudgeZoneToTier(in.RuleEntries[i].Zone, in.RuleEntries[i].Tier)
		if zErr != nil {
			return nil, fmt.Errorf("deploy_rulebook ruleEntries[%d]: %w", i, zErr)
		}
		if wErr := enforceJudgeWriteAccess(ctx, "rules(deploy_rulebook)", shard, et, in.RuleEntries[i].Kind, in.AnchorAfter); wErr != nil {
			return nil, wErr
		}
		in.RuleEntries[i].Tier = et
	}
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
			committedClauses := make([]reasoning.CommittedRule, 0, len(rawClauses))
			for _, rc := range rawClauses {
				c := strings.TrimSpace(rc)
				if c == "" {
					continue
				}
				if !strings.HasSuffix(c, ".") {
					c += "."
				}
				normClauses = append(normClauses, c)
				committedClauses = append(committedClauses, reasoning.CommittedRule{RuleText: c, Level: re.Tier})
			}
			if _, err := reasoning.CompileCommittedRules(committedClauses); err != nil {
				return nil, fmt.Errorf("deploy_rulebook pre-validation failed: ruleEntries[%d] invalid: %w", i, err)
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
	factCommits := make([]*judge.LawBookCommitResult, 0, len(in.FactEntries))
	for i, fe := range in.FactEntries {
		res, err := tb.mem.AssertFact(ctx, judge.AssertFactInput{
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
			dag, err := tb.mem.CommitPolicy(ctx, judge.CommitPolicyInput{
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
		res, err := tb.mem.CommitRules(ctx, judge.CommitRulesInput{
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
		offer, err := tb.mem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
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
	case "pool_list":
		subs := tb.verdictStore.ListCommunityNotes()
		return map[string]any{"count": len(subs), "submissions": subs}, nil
	case "pool_submit":
		return tb.verdictStore.SubmitCommunityNote(ctx, verdictstore.SubmitPoolNoteInput{
			ID:           in.SubmissionID,
			Title:        in.Title,
			AuthorPubHex: in.AuthorPubHex,
			Markdown:     in.Markdown,
		})
	case "pool_endorse":
		return tb.verdictStore.EndorseCommunityNoteWithBSV(ctx, verdictstore.EndorsePoolNoteInput{
			SubmissionID:   in.SubmissionID,
			PayerPubHex:    in.PayerPubHex,
			PayerSigHex:    in.PayerSigHex,
			PaymentBeefHex: in.PaymentBeefHex,
		})
	case "pool_evaluate":
		return tb.verdictStore.EvaluateAndPromoteCommunityNote(ctx, in.AgentID, in.SubmissionID)
	default:
		return nil, fmt.Errorf("unsupported store action %q (expected config|pool_list|pool_submit|pool_endorse|pool_evaluate)", in.Action)
	}
}

func (tb *Toolbox) callAdjudicateTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecAdjudicate)
}

func (tb *Toolbox) callStoreTool(ctx context.Context, raw json.RawMessage) (any, error) {
	return callTypedTool(ctx, raw, tb.ExecStore)
}
