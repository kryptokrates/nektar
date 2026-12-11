package memory

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	catchUpCommitKVPrefix = "catchup_commit_v2:"
	catchUpCommitIndexKey = "catchup_commit_index_v2"
	maxCatchUpSessions    = 256
	defaultCatchUpLimit   = 25
	maxCatchUpLimit       = 100
)

// CatchUpInput requests a topological commit-DAG delta of verified memory state changes
// committed since a caller's prior Git CommitHash (`SinceCommit`) or session watermark.
type CatchUpInput struct {
	Memory           string            `json:"memory,omitempty"`
	CWD              string            `json:"cwd,omitempty"`
	SessionID        string            `json:"sessionId,omitempty"`
	ClientID         string            `json:"clientId,omitempty"`
	SinceCommit      string            `json:"sinceCommit,omitempty"`
	SinceCommits     map[string]string `json:"sinceCommits,omitempty"`
	Limit            int               `json:"limit,omitempty"`
	ExcludeSelfAgent bool              `json:"excludeSelfAgent,omitempty"`
	AdvanceCursor    *bool             `json:"advanceCursor,omitempty"` // default true when SessionID != ""
	Principal        policy.Principal  `json:"-"`
	CallerPub        string            `json:"-"`
}

// CatchUpEvent represents one verified memory commit/fragment surfaced in a catch-up delta.
// Context fragments and memory fragments share the exact same Git-committed FragmentRecord model.
type CatchUpEvent struct {
	Shard         string `json:"shard"`
	Seq           int64  `json:"seq"`
	CommitHash    string `json:"commitHash,omitempty"`
	Path          string `json:"path,omitempty"`
	Class         string `json:"class,omitempty"`
	ChangeKind    string `json:"changeKind"` // new | supersedes | contradicts | action_receipt | compaction_checkpoint | remote_sync
	SupersedesSeq int64  `json:"supersedesSeq,omitempty"`
	ConflictSeq   int64  `json:"conflictSeq,omitempty"`
	OriginAgent   string `json:"originAgent,omitempty"`
	OriginDevice  string `json:"originDevice,omitempty"`
	Level         int    `json:"level,omitempty"`
	Text          string `json:"text"`
	AnchorState   string `json:"anchorState,omitempty"`
	CreatedAt     int64  `json:"createdAt"`
}

// CatchUpResult holds the topological commit-DAG delta and the advanced Git CommitHash watermarks.
type CatchUpResult struct {
	HeadCommit  string            `json:"headCommit,omitempty"`
	PrevCommit  string            `json:"prevCommit,omitempty"`
	HeadCommits map[string]string `json:"headCommits,omitempty"`
	PrevCommits map[string]string `json:"prevCommits,omitempty"`
	HasMore     bool              `json:"hasMore"`
	Count       int               `json:"count"`
	SessionID   string            `json:"sessionId,omitempty"`
	ClientID    string            `json:"clientId,omitempty"`
	Events      []CatchUpEvent    `json:"events"`
	TruthNote   string            `json:"truthNote"`
}

type persistedCatchUpShardState struct {
	HeadCommit string   `json:"headCommit,omitempty"`
	ExtraSeen  []string `json:"extraSeen,omitempty"`
}

type persistedCatchUpCommits struct {
	Shards    map[string]persistedCatchUpShardState `json:"shards"`
	UpdatedAt int64                                 `json:"updatedAt"`
}

// ParseCatchUpCommit validates a canonical 64-hex Git/Metanet CommitHash string (empty allowed).
func ParseCatchUpCommit(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", nil
	}
	if len(s) != 64 {
		return "", fmt.Errorf("memory: invalid sinceCommit %q (want 64-char hex commit hash)", raw)
	}
	if _, err := hex.DecodeString(s); err != nil {
		return "", fmt.Errorf("memory: invalid sinceCommit %q: %w", raw, err)
	}
	return s, nil
}

func catchUpSessionKey(clientID, sessionID string) string {
	c := core.NormalizeDockClientID(clientID)
	if c == "" {
		c = "default"
	}
	sid := strings.TrimSpace(sessionID)
	if len(sid) > 96 {
		sid = sid[:96]
	}
	return catchUpCommitKVPrefix + c + ":" + sid
}

func (s *Service) loadCatchUpState(clientID, sessionID string) persistedCatchUpCommits {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return persistedCatchUpCommits{}
	}
	var st persistedCatchUpCommits
	ok, err := s.db.GetJSON(catchUpSessionKey(clientID, sessionID), &st)
	if err != nil || !ok || st.Shards == nil {
		return persistedCatchUpCommits{Shards: make(map[string]persistedCatchUpShardState)}
	}
	return st
}

func (s *Service) saveCatchUpState(clientID, sessionID string, st persistedCatchUpCommits) {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	key := catchUpSessionKey(clientID, sessionID)
	now := time.Now().Unix()
	st.UpdatedAt = now
	_ = s.db.SetJSON(key, st)

	var idx map[string]int64
	_, _ = s.db.GetJSON(catchUpCommitIndexKey, &idx)
	if idx == nil {
		idx = make(map[string]int64)
	}
	idx[key] = now
	if len(idx) > maxCatchUpSessions {
		type kv struct {
			k string
			t int64
		}
		all := make([]kv, 0, len(idx))
		for k, t := range idx {
			all = append(all, kv{k: k, t: t})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].t < all[j].t })
		for i := 0; i < len(all)-maxCatchUpSessions; i++ {
			delete(idx, all[i].k)
			_ = s.db.DeleteKV(all[i].k)
		}
	}
	_ = s.db.SetJSON(catchUpCommitIndexKey, idx)
}

func (s *Service) resolveCatchUpShards(singleShard string) ([]string, error) {
	if singleShard != "" {
		if err := ValidateShardName(singleShard, false); err != nil {
			return nil, err
		}
		return []string{singleShard}, nil
	}
	all, err := s.db.ListShards()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(all))
	for _, sh := range all {
		if IsSystemShard(sh) || strings.HasPrefix(sh, "code-") || strings.HasPrefix(sh, "repo-") || strings.HasPrefix(sh, "import:") {
			continue
		}
		out = append(out, sh)
	}
	sort.Strings(out)
	return out, nil
}

// collectCatchUpStopCommits gathers `sinceCommit` (plus any mid-page `extraSeen` commits) and
// all of their reachable DAG ancestors — including merged 1-way peer capsule commits — so delta
// traversal never re-emits previously caught-up local or peer-synced commits.
func (s *Service) collectCatchUpStopCommits(sinceCommit string, extraSeen []string) map[string]bool {
	stop := make(map[string]bool)
	var queue []string
	if sinceCommit != "" {
		stop[sinceCommit] = true
		queue = append(queue, sinceCommit)
	}
	for _, h := range extraSeen {
		if h != "" && !stop[h] {
			stop[h] = true
			queue = append(queue, h)
		}
	}
	for len(queue) > 0 && len(stop) < 8192 {
		cur := queue[0]
		queue = queue[1:]
		row, err := s.db.GetMemCommit(cur)
		if err != nil {
			continue
		}
		c := commitFromRow(row)
		for _, p := range c.Parents {
			if p.CommitHash != "" && !stop[p.CommitHash] {
				stop[p.CommitHash] = true
				queue = append(queue, p.CommitHash)
			}
		}
	}
	return stop
}

// collectCatchUpDeltaCommits performs a post-order topological walk from `headHash` stopping at
// `stopSet`, traversing both first-parent local commits and second-parent merged peer commits.
func (s *Service) collectCatchUpDeltaCommits(headHash string, stopSet map[string]bool) []store.MemCommitRow {
	if headHash == "" || stopSet[headHash] {
		return nil
	}
	visited := make(map[string]bool)
	var out []store.MemCommitRow
	var dfs func(h string)
	dfs = func(h string) {
		if h == "" || stopSet[h] || visited[h] {
			return
		}
		visited[h] = true
		row, err := s.db.GetMemCommit(h)
		if err != nil {
			return
		}
		c := commitFromRow(row)
		for _, p := range c.Parents {
			dfs(p.CommitHash)
		}
		out = append(out, row)
	}
	dfs(headHash)
	return out
}

// ResolveWorkspaceMemoryForCWD resolves the longest matching watched workspace Memory for cwd,
// falling back to "default" when cwd does not fall under any watched repository root.
func (s *Service) ResolveWorkspaceMemoryForCWD(cwd string) string {
	if s == nil || strings.TrimSpace(cwd) == "" {
		return "default"
	}
	absCWD, err := filepath.Abs(strings.TrimSpace(cwd))
	if err != nil {
		return "default"
	}
	repos, err := s.ListWatchedRepos()
	if err != nil {
		return "default"
	}
	normCWD := strings.ToLower(filepath.Clean(absCWD))
	bestLen := 0
	bestShard := "default"
	for _, r := range repos {
		root := strings.ToLower(filepath.Clean(r.RootPath))
		if root == "" {
			continue
		}
		if normCWD == root || strings.HasPrefix(normCWD, root+string(os.PathSeparator)) {
			if len(root) > bestLen && strings.TrimSpace(r.Shard) != "" {
				bestLen = len(root)
				bestShard = strings.TrimSpace(r.Shard)
			}
		}
	}
	return bestShard
}

// CatchUp returns topological commit-DAG deltas committed after the caller's Git CommitHash
// (`SinceCommit` or session watermark) while strictly enforcing Cedar + CLKA (L0/L25/L80) clearance.
func (s *Service) CatchUp(ctx context.Context, in CatchUpInput) (*CatchUpResult, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("memory: store unavailable")
	}
	singleShard := strings.TrimSpace(in.Memory)
	if singleShard == "" && strings.TrimSpace(in.CWD) != "" {
		if resolved := s.ResolveWorkspaceMemoryForCWD(in.CWD); resolved != "" && resolved != "default" {
			singleShard = resolved
		}
	}
	explicitSince, err := ParseCatchUpCommit(in.SinceCommit)
	if err != nil {
		return nil, err
	}
	explicitMap := make(map[string]string, len(in.SinceCommits))
	for k, v := range in.SinceCommits {
		pv, pErr := ParseCatchUpCommit(v)
		if pErr != nil {
			return nil, pErr
		}
		if strings.TrimSpace(k) != "" && pv != "" {
			explicitMap[strings.TrimSpace(k)] = pv
		}
	}
	shards, err := s.resolveCatchUpShards(singleShard)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultCatchUpLimit
	}
	limit = min(limit, maxCatchUpLimit)

	fctx := s.buildCatchUpFilterCtx(in)
	saved := s.loadCatchUpState(in.ClientID, in.SessionID)
	if saved.Shards == nil {
		saved.Shards = make(map[string]persistedCatchUpShardState)
	}

	events := make([]CatchUpEvent, 0, limit)
	headCommits := make(map[string]string, len(shards))
	prevCommits := make(map[string]string, len(shards))
	hasMore := false

	for _, sh := range shards {
		prevSt := saved.Shards[sh]
		since := prevSt.HeadCommit
		var extraSeen []string
		if explicitSince != "" && (singleShard != "" || len(shards) == 1) {
			since = explicitSince
		} else if mv, ok := explicitMap[sh]; ok {
			since = mv
		} else {
			extraSeen = prevSt.ExtraSeen
		}
		if since != "" {
			prevCommits[sh] = since
		}

		shEvents, newSt, shMore := s.catchUpSingleShard(ctx, sh, since, extraSeen, limit-len(events), fctx)
		events = append(events, shEvents...)
		if newSt.HeadCommit != "" {
			headCommits[sh] = newSt.HeadCommit
			saved.Shards[sh] = newSt
		}
		if shMore {
			hasMore = true
			break
		}
	}

	advance := strings.TrimSpace(in.SessionID) != ""
	if in.AdvanceCursor != nil {
		advance = *in.AdvanceCursor
	}
	if advance && strings.TrimSpace(in.SessionID) != "" {
		s.saveCatchUpState(in.ClientID, in.SessionID, saved)
	}

	res := &CatchUpResult{
		HeadCommits: headCommits,
		PrevCommits: prevCommits,
		HasMore:     hasMore,
		Count:       len(events),
		SessionID:   strings.TrimSpace(in.SessionID),
		ClientID:    strings.TrimSpace(in.ClientID),
		Events:      events,
		TruthNote:   reasoning.TruthNote,
	}
	if singleShard != "" {
		res.HeadCommit = headCommits[singleShard]
		res.PrevCommit = prevCommits[singleShard]
	} else if len(shards) == 1 {
		res.HeadCommit = headCommits[shards[0]]
		res.PrevCommit = prevCommits[shards[0]]
	}
	return res, nil
}

func (s *Service) catchUpSingleShard(
	ctx context.Context,
	shard, sinceCommit string,
	extraSeen []string,
	remLimit int,
	fctx catchUpFilterCtx,
) ([]CatchUpEvent, persistedCatchUpShardState, bool) {
	br, err := s.db.GetMemBranch(shard, "main")
	if err != nil || br.HeadCommit == "" {
		_ = s.backfillSingleLegacyRepo(ctx, shard)
		br, err = s.db.GetMemBranch(shard, "main")
		if err != nil || br.HeadCommit == "" {
			return nil, persistedCatchUpShardState{HeadCommit: sinceCommit}, false
		}
	}
	if br.HeadCommit == sinceCommit && len(extraSeen) == 0 {
		return nil, persistedCatchUpShardState{HeadCommit: br.HeadCommit}, false
	}
	if remLimit <= 0 {
		return nil, persistedCatchUpShardState{HeadCommit: sinceCommit, ExtraSeen: extraSeen}, true
	}

	stopSet := s.collectCatchUpStopCommits(sinceCommit, extraSeen)
	commits := s.collectCatchUpDeltaCommits(br.HeadCommit, stopSet)
	if len(commits) == 0 {
		return nil, persistedCatchUpShardState{HeadCommit: br.HeadCommit}, false
	}

	seenSeq := make(map[int64]bool, len(commits))
	events := make([]CatchUpEvent, 0, min(len(commits), remLimit))
	newExtra := append([]string(nil), extraSeen...)

	for _, cRow := range commits {
		if cRow.Seq <= 0 || seenSeq[cRow.Seq] {
			newExtra = appendBoundedCommit(newExtra, cRow.CommitHash)
			continue
		}
		if len(events) >= remLimit {
			return events, persistedCatchUpShardState{
				HeadCommit: sinceCommit,
				ExtraSeen:  newExtra,
			}, true
		}
		seenSeq[cRow.Seq] = true
		newExtra = appendBoundedCommit(newExtra, cRow.CommitHash)

		rec, gErr := s.db.GetFragment(shard, cRow.Seq)
		if gErr != nil || rec.Forgotten {
			continue
		}
		ev, ok := s.buildCatchUpEvent(ctx, rec, cRow.CommitHash, fctx)
		if !ok {
			continue
		}
		events = append(events, ev)
	}
	return events, persistedCatchUpShardState{HeadCommit: br.HeadCommit}, false
}

func appendBoundedCommit(list []string, hash string) []string {
	if hash == "" || len(list) >= 256 {
		return list
	}
	return append(list, hash)
}

type catchUpFilterCtx struct {
	polText     string
	principal   policy.Principal
	openOpts    openPlaintextOpts
	excludeSelf bool
	selfNorm    string
}

func (s *Service) buildCatchUpFilterCtx(in CatchUpInput) catchUpFilterCtx {
	principal := in.Principal
	if principal.ID == "" {
		principal = ownerPrincipal()
	}
	callerPub := strings.TrimSpace(in.CallerPub)
	if callerPub == "" && s.port != nil {
		callerPub = s.port.IdentityPubHex()
	}
	s.mu.RLock()
	polText := s.policyText
	s.mu.RUnlock()
	return catchUpFilterCtx{
		polText:     polText,
		principal:   principal,
		openOpts:    openPlaintextOpts{principal: principal, callerPub: callerPub},
		excludeSelf: in.ExcludeSelfAgent,
		selfNorm:    core.NormalizeDockClientID(in.ClientID),
	}
}

func (s *Service) buildCatchUpEvent(ctx context.Context, r store.FragmentRecord, commitHash string, fctx catchUpFilterCtx) (CatchUpEvent, bool) {
	dec, aErr := policy.Authorize(fctx.polText, fctx.principal, "read", policy.Resource{
		Type:  "Fragment",
		ID:    fmt.Sprintf("%s#%d", r.Shard, r.Seq),
		Level: int64(r.Level),
		Shard: r.Shard,
		Class: r.Class,
	})
	if aErr != nil || !dec.Allow {
		return CatchUpEvent{}, false
	}
	plainBytes, ok := s.openFragmentPlaintext(ctx, r, fctx.openOpts)
	if !ok || len(plainBytes) == 0 {
		return CatchUpEvent{}, false
	}
	meta := classifyCatchUpFragment(r)
	if fctx.excludeSelf && fctx.selfNorm != "" && strings.EqualFold(meta.originAgent, fctx.selfNorm) {
		return CatchUpEvent{}, false
	}
	anchorState := "unanchored"
	if r.BatchN >= 0 {
		anchorState = "anchored"
	}
	ch := commitHash
	if ch == "" {
		ch = r.CommitHash
	}
	return CatchUpEvent{
		Shard:         r.Shard,
		Seq:           r.Seq,
		CommitHash:    ch,
		Path:          r.Path,
		Class:         r.Class,
		ChangeKind:    meta.changeKind,
		SupersedesSeq: meta.supersedesSeq,
		ConflictSeq:   meta.conflictSeq,
		OriginAgent:   meta.originAgent,
		OriginDevice:  meta.originDevice,
		Level:         r.Level,
		Text:          strings.TrimSpace(string(plainBytes)),
		AnchorState:   anchorState,
		CreatedAt:     r.CreatedAt,
	}, true
}

type catchUpFragMeta struct {
	originAgent   string
	originDevice  string
	changeKind    string
	supersedesSeq int64
	conflictSeq   int64
}

func classifyCatchUpFragment(r store.FragmentRecord) catchUpFragMeta {
	meta := catchUpFragMeta{
		changeKind:    "new",
		supersedesSeq: r.Supersedes,
	}
	if prov, err := core.ParseProvenance(r.Provenance); err == nil {
		src := strings.TrimSpace(prov.Source)
		switch {
		case strings.HasPrefix(src, "dock:"):
			meta.originAgent = strings.TrimPrefix(src, "dock:")
		case strings.HasPrefix(src, "hook:"):
			meta.originAgent = strings.TrimPrefix(src, "hook:")
		case strings.HasPrefix(src, "device:"):
			meta.originDevice = strings.TrimPrefix(src, "device:")
		default:
			meta.originAgent = src
		}
		for _, ref := range prov.Refines {
			switch ref.Kind {
			case core.RefinementContradicts:
				meta.conflictSeq = ref.TargetSeq
				meta.changeKind = "contradicts"
			case core.RefinementSupersedes:
				if meta.supersedesSeq == 0 {
					meta.supersedesSeq = ref.TargetSeq
				}
				if meta.changeKind == "new" {
					meta.changeKind = "supersedes"
				}
			}
		}
	}
	switch {
	case r.Class == "action-receipt":
		meta.changeKind = "action_receipt"
	case r.Class == "compaction-checkpoint":
		meta.changeKind = "compaction_checkpoint"
	case meta.changeKind == "new" && meta.supersedesSeq > 0:
		meta.changeKind = "supersedes"
	case meta.changeKind == "new" && (meta.originDevice != "" || r.Tainted):
		meta.changeKind = "remote_sync"
	}
	return meta
}
