package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func resolveFreshnessHubs(override string) []string {
	if strings.TrimSpace(override) == "" {
		return server.DefaultFreshnessHubs()
	}
	var out []string
	for part := range strings.SplitSeq(override, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return server.DefaultFreshnessHubs()
	}
	return out
}

func freshnessShardTagFromEvidence(ev judge.AuditFragmentEvidence) string {
	if ev.Proof == nil {
		return ""
	}
	var genesisTxID string
	if len(ev.Proof.ChainTail) > 0 && ev.Proof.ChainTail[0].TxID != "" {
		genesisTxID = ev.Proof.ChainTail[0].TxID
	} else if ev.Proof.Anchor.N == 0 {
		genesisTxID = ev.Proof.Anchor.TxID
	}
	raw, err := hex.DecodeString(strings.TrimSpace(genesisTxID))
	if err != nil || len(raw) != 32 {
		return ""
	}
	return core.ComputeAnchorShardTag(raw)
}

func enforceFreshnessCLI(filePath, netFlag string, offlineStructural bool, hubsOverride string, showUTXO, asJSON bool) error {
	raw, err := os.ReadFile(filepath.Clean(filePath)) //nolint:gosec // operator CLI receipt path
	if err != nil {
		return err
	}
	var bundle judge.AuditBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("freshness: parse bundle JSON: %w", err)
	}
	netName := strings.TrimSpace(netFlag)
	if netName == "" {
		netName = strings.TrimSpace(bundle.Receipt.Network)
	}
	if netName == "" {
		netName = "main"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tracker, memoryMode, err := buildVerifyTracker(netName, offlineStructural)
	if err != nil {
		return err
	}
	hubs := resolveFreshnessHubs(hubsOverride)
	spendOpts := spendCheckOptsFromEnv(netName)
	results := make(map[string]verifycore.FreshnessVerdict, len(bundle.Citations))
	var failed []string
	for key, ev := range bundle.Citations {
		if ev.Leaf == "" || ev.Proof == nil {
			results[key] = verifycore.VerifyFragmentFreshness(ctx, verifycore.FreshnessCheckInput{OldBatchN: -1})
			continue
		}
		shardTag := freshnessShardTagFromEvidence(ev)
		if shardTag == "" && len(strings.TrimSpace(ev.Proof.Anchor.TxID)) != 64 {
			results[key] = verifycore.VerifyFragmentFreshness(ctx, verifycore.FreshnessCheckInput{
				OldBatchN:  int64(ev.Proof.Anchor.N), //nolint:gosec // G115: anchor sequence fits int64
				OldLeafHex: ev.Leaf,
			})
			continue
		}
		v := server.CheckFreshnessWithUTXOBackstop(ctx, server.FreshnessOverlayOptions{
			HubURLs:           hubs,
			ShardTag:          shardTag,
			OldBatchN:         int64(ev.Proof.Anchor.N), //nolint:gosec // G115: anchor sequence fits int64
			OldLeafHex:        ev.Leaf,
			AnchorTxID:        ev.Proof.Anchor.TxID,
			AnchorVout:        ev.Proof.Anchor.OutputIndex,
			Network:           netName,
			SpendOpts:         spendOpts,
			IncludeLatestUTXO: showUTXO,
			Tracker:           tracker,
			OfflineStructural: memoryMode,
		})
		results[key] = v
		switch v.Status {
		case verifycore.FreshnessSuperseded, verifycore.FreshnessContradicted, verifycore.FreshnessForgotten, verifycore.FreshnessEquivocationDetected:
			failed = append(failed, fmt.Sprintf("%s: %s (%s)", key, v.Status, v.Summary))
		}
	}
	if asJSON {
		if err := printJSON(map[string]any{"freshness": results}); err != nil {
			return err
		}
	} else {
		for key, v := range results {
			fmt.Printf("  Freshness [%s]: %s — %s\n", key, v.Status, v.Summary)
			printLatestUTXOBlock("    ", v.LatestUTXO)
		}
	}
	if len(failed) > 0 {
		return cliExitError{
			Code:   1,
			Msg:    "FRESHNESS_REFUSED: " + strings.Join(failed, "; "),
			Silent: true,
		}
	}
	return nil
}

func shortHexCLI(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 16 {
		return s
	}
	return s[:12] + "…" + s[len(s)-4:]
}

func printLatestUTXOBlock(indent string, u *verifycore.AnchorUTXOSnapshot) {
	if u == nil {
		return
	}
	stateLabel := "SPENT"
	if u.Unspent {
		stateLabel = "UNSPENT"
	}
	hopNote := ""
	if u.Hops > 0 {
		hopNote = fmt.Sprintf(" · %d hop(s)", u.Hops)
	}
	if u.ClosedOrReanchored {
		hopNote += " · closed/reanchored"
	} else if u.Truncated {
		hopNote += " · truncated"
	}
	fmt.Printf("%sLatest UTXO: %s:%d [%s%s]\n", indent, u.TxID, u.OutputIndex, stateLabel, hopNote)
	if u.OwnerPub != "" || u.StateHash != "" {
		fmt.Printf("%s  batch N=%d · size=%d · owner=%s\n", indent, u.N, u.Size, shortHexCLI(u.OwnerPub))
		fmt.Printf("%s  R=%s · StateHash=%s · MmrRoot=%s\n", indent, shortHexCLI(u.R), shortHexCLI(u.StateHash), shortHexCLI(u.MmrRoot))
		fmt.Printf("%s  (Headers & hashes only — no plaintext on-chain.)\n", indent)
	}
}
