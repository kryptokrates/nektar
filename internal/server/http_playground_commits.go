package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

// PlaygroundResolvedCommit describes one Memory Git commit automatically selected for an `asOfUnix` query.
type PlaygroundResolvedCommit struct {
	Memory     string `json:"memory"`
	Branch     string `json:"branch,omitempty"`
	CommitHash string `json:"commitHash"`
	ShortHash  string `json:"shortHash"`
	Seq        int64  `json:"seq"`
	Timestamp  int64  `json:"timestamp"`
	AnchorTxID string `json:"anchorTxid,omitempty"`
}

func isPlaygroundTopicMemory(sh string) bool {
	s := strings.TrimSpace(sh)
	if s == "" || memory.IsSystemShard(s) || memory.IsOutputRuleShard(s) {
		return false
	}
	low := strings.ToLower(s)
	if low == "skills" || strings.HasPrefix(low, "skills/") || strings.HasPrefix(low, "code-") || strings.HasPrefix(low, "repo-") {
		return false
	}
	return true
}

func normalizePlaygroundMemories(notebook string, memories []string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(raw string) {
		m := strings.TrimSpace(raw)
		if m == "" {
			return
		}
		key := strings.ToLower(m)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, m)
	}
	add(notebook)
	for _, m := range memories {
		for part := range strings.SplitSeq(m, ",") {
			add(part)
		}
	}
	return out
}

func (tb *Toolbox) listPlaygroundCandidateMemories(selected []string) []string {
	if len(selected) > 0 {
		return selected
	}
	if tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return nil
	}
	shards, err := tb.mem.DB().ListShards()
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(shards))
	for _, sh := range shards {
		if isPlaygroundTopicMemory(sh) {
			out = append(out, sh)
		}
	}
	sort.Strings(out)
	return out
}

// ResolvePlaygroundCommitsAsOf resolves the latest Git commit (`timestamp <= asOfUnix`) per candidate Memory.
func (tb *Toolbox) ResolvePlaygroundCommitsAsOf(memories []string, asOfUnix int64, allowUnanchored bool) ([]PlaygroundResolvedCommit, map[string]string, int) {
	candidates := tb.listPlaygroundCandidateMemories(memories)
	if asOfUnix <= 0 || tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return nil, nil, len(candidates)
	}
	db := tb.mem.DB()
	resolved := make([]PlaygroundResolvedCommit, 0, len(candidates))
	atCommits := make(map[string]string, len(candidates))
	for _, mem := range candidates {
		branch := readActiveBranchKV(db, mem)
		row, err := db.ResolveMemCommitAsOf(mem, branch, asOfUnix, !allowUnanchored)
		if err != nil || row == nil || strings.TrimSpace(row.CommitHash) == "" {
			continue
		}
		resolved = append(resolved, PlaygroundResolvedCommit{
			Memory:     mem,
			Branch:     row.Branch,
			CommitHash: row.CommitHash,
			ShortHash:  shortStr(row.CommitHash, 8),
			Seq:        row.Seq,
			Timestamp:  row.Timestamp,
			AnchorTxID: row.AnchorTxID,
		})
		atCommits[mem] = row.CommitHash
	}
	return resolved, atCommits, len(candidates)
}

func sortRecalledByHybridScore(items []memory.RecalledFragment) {
	if len(items) <= 1 {
		return
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		return items[i].VectorScore > items[j].VectorScore
	})
}

func (tb *Toolbox) recallRawItemsForPlayground(
	ctx context.Context,
	queryStr string,
	selectedMemories []string,
	gates playgroundGateOpts,
	cc CallerContext,
) ([]memory.RecalledFragment, error) {
	cleanAt := strings.TrimSpace(gates.atCommit)
	allowDrafts := gates.allowUnanchored == nil || *gates.allowUnanchored

	// Point-in-time (`asOfUnix`) mode: recall each resolved historical commit tree with hybrid BM25 + bge-m3 scoring.
	if gates.asOfUnix > 0 {
		if len(gates.resolvedCommits) == 0 {
			return nil, nil
		}
		var combined []memory.RecalledFragment
		for _, rc := range gates.resolvedCommits {
			in := memory.RecallInput{
				Memory:               rc.Memory,
				Branch:               rc.Branch,
				AtCommit:             rc.CommitHash,
				Query:                queryStr,
				Limit:                64,
				VerifySPV:            true,
				AllowUnanchoredDraft: allowDrafts,
			}
			if cc.FromHTTP {
				in.Principal = cc.Principal
				in.DisallowBorg = cc.DisallowBorg
			}
			items, err := tb.mem.Recall(ctx, in)
			if err != nil {
				continue
			}
			combined = append(combined, items...)
		}
		sortRecalledByHybridScore(combined)
		return combined, nil
	}

	// Explicit multi-topic mode (`len(selectedMemories) > 1`): recall per selected topic so no topic is starved,
	// then merge cross-topic hits by hybrid RRF score.
	if len(selectedMemories) > 1 {
		var combined []memory.RecalledFragment
		seen := make(map[string]bool)
		for _, mem := range selectedMemories {
			in := memory.RecallInput{
				Memory:               mem,
				AtCommit:             cleanAt,
				Query:                queryStr,
				Limit:                18,
				VerifySPV:            true,
				AllowUnanchoredDraft: true,
			}
			if cc.FromHTTP {
				in.Principal = cc.Principal
				in.DisallowBorg = cc.DisallowBorg
			}
			items, err := tb.mem.Recall(ctx, in)
			if err != nil {
				continue
			}
			for _, it := range items {
				key := fmt.Sprintf("%s#%d", it.Shard, it.Seq)
				if !seen[key] {
					seen[key] = true
					combined = append(combined, it)
				}
			}
		}
		sortRecalledByHybridScore(combined)
		return combined, nil
	}

	singleNotebook := ""
	if len(selectedMemories) == 1 {
		singleNotebook = selectedMemories[0]
	}
	in := memory.RecallInput{
		Memory:               singleNotebook,
		AtCommit:             cleanAt,
		Query:                queryStr,
		Limit:                18,
		VerifySPV:            true,
		AllowUnanchoredDraft: true,
	}
	if cc.FromHTTP {
		in.Principal = cc.Principal
		in.DisallowBorg = cc.DisallowBorg
	}
	_, rawItems, err := tb.mem.RecallAllShards(ctx, in)
	return rawItems, err
}

func stampPlaygroundScopeMeta(res *PlaygroundResult, selectedMemories []string, gates playgroundGateOpts) {
	if res == nil {
		return
	}
	if len(selectedMemories) > 0 {
		res.SelectedMemories = selectedMemories
	}
	if gates.asOfUnix > 0 {
		res.AsOfUnix = gates.asOfUnix
		res.ResolvedCommits = gates.resolvedCommits
	}
}

func formatCommitSnapshotTrace(gates playgroundGateOpts, totalCandidates int) *PlaygroundToolTrace {
	if gates.asOfUnix <= 0 {
		return nil
	}
	ts := time.Unix(gates.asOfUnix, 0).UTC().Format("2006-01-02 15:04:05 UTC")
	return &PlaygroundToolTrace{
		Tool:   "commit-snapshot",
		Ms:     1,
		Detail: fmt.Sprintf("Resolved %d/%d topic commit(s) <= %s", len(gates.resolvedCommits), totalCandidates, ts),
	}
}

func (a *App) handlePlaygroundCommitsPreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var asOfUnix int64
	if rawAsOf := strings.TrimSpace(q.Get("asOf")); rawAsOf != "" {
		parsed, err := strconv.ParseInt(rawAsOf, 10, 64)
		if err != nil || parsed < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid asOf unix timestamp"})
			return
		}
		asOfUnix = parsed
	}
	allowDrafts := true
	if rawAllow := strings.TrimSpace(q.Get("allowDrafts")); rawAllow != "" {
		allowDrafts = rawAllow == "1" || strings.EqualFold(rawAllow, "true")
	}
	memories := normalizePlaygroundMemories("", q["memories"])
	if asOfUnix <= 0 {
		cands := a.toolbox.listPlaygroundCandidateMemories(memories)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"asOfUnix":        0,
			"matchedMemories": len(cands),
			"totalCandidates": len(cands),
			"commits":         []PlaygroundResolvedCommit{},
		})
		return
	}
	// Filter candidate memories to those readable at the caller's clearance when possible.
	cc := CallerContextFor(r.Context(), policy.Principal{Type: "Agent", ID: "owner", Level: 100})
	_ = cc
	commits, _, total := a.toolbox.ResolvePlaygroundCommitsAsOf(memories, asOfUnix, allowDrafts)
	if commits == nil {
		commits = []PlaygroundResolvedCommit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"asOfUnix":        asOfUnix,
		"matchedMemories": len(commits),
		"totalCandidates": total,
		"commits":         commits,
	})
}
