package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxVerifyLawBookJSONBytes = 16 << 20 // 16 MiB local JSON Rules verification cap

var embeddedReceiptTokenRE = regexp.MustCompile(`\bnektar[rp]1\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*\b`)

func extractMarkdownReceiptTokens(markdown string) []string {
	matches := embeddedReceiptTokenRE.FindAllString(markdown, 64)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
		if len(out) == 32 {
			break
		}
	}
	return out
}

func loadLawBookJSONBytesForVerify(ctx context.Context, in MCPVerifyJudgeInput) ([]byte, error) {
	if len(in.LawBookJSON) > 0 && string(in.LawBookJSON) != "null" {
		return in.LawBookJSON, nil
	}
	rawPath := strings.TrimSpace(in.LawBookJSONPath)
	if rawPath == "" {
		return nil, errors.New("verify action=lawbook requires lawBookJson or lawBookJsonPath")
	}
	if err := requireOperatorForJudgeTool(ctx, "verify(lawBookJsonPath)"); err != nil {
		return nil, err
	}
	cleanPath := filepath.Clean(rawPath)
	if !strings.EqualFold(filepath.Ext(cleanPath), ".json") {
		return nil, fmt.Errorf("verify lawBookJsonPath must point to a .json file (got %q)", filepath.Base(cleanPath))
	}
	f, err := os.Open(cleanPath) //nolint:gosec // operator-authenticated local JSON Rules verification path
	if err != nil {
		return nil, fmt.Errorf("open lawBookJsonPath %q: %w", cleanPath, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat lawBookJsonPath %q: %w", cleanPath, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("lawBookJsonPath %q must be a regular file", cleanPath)
	}
	if st.Size() > maxVerifyLawBookJSONBytes {
		return nil, fmt.Errorf("lawBookJsonPath %q exceeds %d MiB cap", cleanPath, maxVerifyLawBookJSONBytes>>20)
	}
	rawJSON, err := io.ReadAll(io.LimitReader(f, maxVerifyLawBookJSONBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read lawBookJsonPath %q: %w", cleanPath, err)
	}
	if len(rawJSON) > maxVerifyLawBookJSONBytes {
		return nil, fmt.Errorf("lawBookJsonPath %q exceeds %d MiB cap", cleanPath, maxVerifyLawBookJSONBytes>>20)
	}
	return rawJSON, nil
}

func (tb *Toolbox) ExecVerifyJudge(ctx context.Context, in MCPVerifyJudgeInput) (any, error) {
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if act == "" {
		switch {
		case (len(in.LawBookJSON) > 0 && string(in.LawBookJSON) != "null") || strings.TrimSpace(in.LawBookJSONPath) != "":
			act = "lawbook"
		case len(in.InstanceDAG) > 0 && string(in.InstanceDAG) != "null":
			act = "instance_dag"
		case len(in.Bundle) > 0 && string(in.Bundle) != "null":
			act = "bundle"
		case strings.TrimSpace(in.Markdown) != "":
			act = "pr_proof"
		default:
			act = "token"
		}
	}
	if act == "pr_proof" || act == "markdown" {
		toks := extractMarkdownReceiptTokens(in.Markdown)
		if len(toks) == 0 {
			return map[string]any{
				"ok":     false,
				"count":  0,
				"reason": "no nektarr1.* or nektarp1.* proof tokens found in markdown",
				"hint":   "Generate a PR proof block via handoff(action=\"pr_proof\") or adjudicate first, then pass its markdown or tokens to verify.",
			}, nil
		}
		in.Tokens = toks
		act = "token"
	}
	switch act {
	case "freshness_check":
		fm := tb.currentFreshness()
		if fm == nil {
			return nil, errors.New("freshness manager unavailable")
		}
		return fm.check(ctx, FreshnessCheckRequest{
			Shard: in.Shard, ShardTag: in.ShardTag, OldBatchN: in.OldBatchN,
			OldLeafHex: in.OldLeafHex, Hubs: in.FreshHubs, Offline: in.Offline, Force: in.Force,
		})
	case "freshness_list":
		fm := tb.currentFreshness()
		if fm == nil {
			return nil, errors.New("freshness manager unavailable")
		}
		return map[string]any{"items": fm.list()}, nil
	case "freshness_watch":
		if err := requireOperatorForJudgeTool(ctx, "verify(freshness_watch)"); err != nil {
			return nil, err
		}
		fm := tb.currentFreshness()
		if fm == nil {
			return nil, errors.New("freshness manager unavailable")
		}
		return fm.watch(ctx, FreshnessWatchItem{
			ShardTag: in.ShardTag, OldBatchN: in.OldBatchN, OldLeafHex: in.OldLeafHex, Label: in.Label, Hubs: in.FreshHubs,
		})
	case "freshness_unwatch":
		if err := requireOperatorForJudgeTool(ctx, "verify(freshness_unwatch)"); err != nil {
			return nil, err
		}
		fm := tb.currentFreshness()
		if fm == nil {
			return nil, errors.New("freshness manager unavailable")
		}
		if err := fm.unwatch(ctx, in.ShardTag, in.OldLeafHex); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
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
		rawJSON, err := loadLawBookJSONBytesForVerify(ctx, in)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.QueryAtom) != "" {
			return verifycore.ReplayQueryAgainstLawBookJSON(rawJSON, in.QueryAtom, in.ExpectedIssuerPubHex)
		}
		return verifycore.VerifyLawBookJSON(rawJSON, in.ExpectedIssuerPubHex)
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
		return verifyBundleWithCheckpoint(ctx, tb.mem, &b, verifycore.AuditVerifyOptions{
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
				if strings.HasPrefix(tok, "nektarp1.") {
					bundle, ver, pErr := verifycore.VerifyProofHeaderToken(ctx, tok, in.ExpectedIssuerPubHex, verifycore.AuditVerifyOptions{
						OfflineStructural: in.OfflineStructural,
						AllowUnanchored:   in.AllowUnanchored || in.OfflineStructural,
					})
					if pErr != nil || ver == nil || !ver.OK {
						allOK = false
						errMsg := ""
						if pErr != nil {
							errMsg = pErr.Error()
						}
						results = append(results, map[string]any{"token": tok, "ok": false, "error": errMsg})
						continue
					}
					shardName := ""
					if bundle != nil && bundle.Adjudication != nil {
						shardName = bundle.Adjudication.Shard
					}
					results = append(results, map[string]any{"token": tok, "ok": true, "verdict": "PROVEN", "shard": shardName, "verification": ver})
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
		tok := strings.TrimSpace(in.Token)
		if tok == "" {
			return nil, errors.New("verify action=token requires token or tokens")
		}
		if strings.HasPrefix(tok, "nektarp1.") {
			bundle, ver, err := verifycore.VerifyProofHeaderToken(ctx, tok, in.ExpectedIssuerPubHex, verifycore.AuditVerifyOptions{
				OfflineStructural: in.OfflineStructural,
				AllowUnanchored:   in.AllowUnanchored || in.OfflineStructural,
			})
			if err != nil {
				return map[string]any{"ok": false, "verdict": "red", "reason": err.Error()}, nil //nolint:nilerr // structured red verdict for MCP caller
			}
			shardName := ""
			queryAtom := ""
			if bundle != nil && bundle.Adjudication != nil {
				shardName = bundle.Adjudication.Shard
				queryAtom = bundle.Adjudication.QueryAtom
			}
			return map[string]any{"ok": ver != nil && ver.OK, "verdict": "PROVEN", "shard": shardName, "queryAtom": queryAtom, "verification": ver}, nil
		}
		return tb.verifyReceiptTokenWithCompanion(ctx, tok)
	default:
		return nil, fmt.Errorf("unsupported verify action %q (expected bundle|token|lawbook)", act)
	}
}

func (tb *Toolbox) SetCompanionVerifier(fn func(ctx context.Context, tok string) *judge.ReceiptVerification) {
	tb.mu.Lock()
	tb.companionVerify = fn
	tb.mu.Unlock()
}

func redactPrivateReceiptForCaller(ver *judge.ReceiptVerification, cc CallerContext) {
	if cc.IsOperator || ver == nil || ver.Receipt == nil || !ver.Receipt.PrivateCitations {
		return
	}
	redacted := *ver.Receipt
	redacted.Answer = "[redacted private proof — operator authentication required to view plaintext]"
	redacted.GroundedClaims = nil
	redacted.Derivations = nil
	redacted.FragmentRefs = nil
	ver.Receipt = &redacted
	ver.TraceText = ""
}

func (tb *Toolbox) verifyReceiptTokenWithCompanion(ctx context.Context, token string) (*judge.ReceiptVerification, error) {
	tok := strings.TrimSpace(token)
	cc := CallerContextFor(ctx, policy.Principal{})
	auth, _ := CallerAuthFromContext(ctx)
	verPrincipal := policy.Principal{Type: "Agent", ID: "verifier", Level: 0}
	if cc.IsOperator {
		verPrincipal = policy.Principal{Type: "Agent", ID: "owner", Level: 100}
	} else if auth.IsDockedApp {
		verPrincipal = policy.Principal{Type: "Agent", ID: "docked", Level: dockedWorkingMemoryMaxTier}
	}
	res, err := tb.mem.VerifyReceiptAuthorized(ctx, tok, 0, verPrincipal)
	if err == nil && res != nil && res.OK {
		redactPrivateReceiptForCaller(res, cc)
		return res, nil
	}
	if strings.HasPrefix(tok, "nektarr1.") && (cc.IsOperator || auth.IsDockedApp) {
		tb.mu.RLock()
		compFn := tb.companionVerify
		tb.mu.RUnlock()
		if compFn != nil {
			if compVer := compFn(ctx, tok); compVer != nil && compVer.OK {
				return compVer, nil
			}
		}
	}
	redactPrivateReceiptForCaller(res, cc)
	return res, err
}
