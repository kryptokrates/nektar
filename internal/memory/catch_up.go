package memory

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	catchUpCursorKVPrefix = "catchup_cursor_v1:"
	catchUpCursorIndexKey = "catchup_cursor_index_v1"
	maxCatchUpSessions    = 256
	defaultCatchUpLimit   = 25
	maxCatchUpLimit       = 100
)

// CatchUpInput requests a chronological delta of verified memory state changes committed
// since a caller's prior cursor or compaction boundary.
type CatchUpInput struct {
	Memory           string           `json:"memory,omitempty"`
	SessionID        string           `json:"sessionId,omitempty"`
	ClientID         string           `json:"clientId,omitempty"`
	SinceCursor      string           `json:"sinceCursor,omitempty"`
	Limit            int              `json:"limit,omitempty"`
	ExcludeSelfAgent bool             `json:"excludeSelfAgent,omitempty"`
	AdvanceCursor    *bool            `json:"advanceCursor,omitempty"` // default true when SessionID != ""
	Principal        policy.Principal `json:"-"`
	CallerPub        string           `json:"-"`
}

// CatchUpEvent represents one verified state change, supersession, contradiction, or completed
// action surfaced in a session catch-up delta.
type CatchUpEvent struct {
	Shard         string `json:"shard"`
	Seq           int64  `json:"seq"`
	RowID         int64  `json:"rowId"`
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

// CatchUpResult holds the chronological catch-up delta and the advanced watermark cursor.
type CatchUpResult struct {
	Cursor      string         `json:"cursor"`
	PrevCursor  string         `json:"prevCursor,omitempty"`
	HasMore     bool           `json:"hasMore"`
	Count       int            `json:"count"`
	SessionID   string         `json:"sessionId,omitempty"`
	ClientID    string         `json:"clientId,omitempty"`
	Events      []CatchUpEvent `json:"events"`
	TruthNote   string         `json:"truthNote"`
}

type persistedCatchUpCursor struct {
	RowID     int64  `json:"rowId"`
	UpdatedAt int64  `json:"updatedAt"`
	Memory    string `json:"memory,omitempty"`
}

// FormatCatchUpCursor renders a monotonic SQLite rowid watermark into a canonical cursor string.
func FormatCatchUpCursor(rowID int64) string {
	if rowID < 0 {
		rowID = 0
	}
	return fmt.Sprintf("v1:%d", rowID)
}

// ParseCatchUpCursor parses a canonical `v1:<rowid>` cursor string.
func ParseCatchUpCursor(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, nil
	}
	numStr, ok := strings.CutPrefix(s, "v1:")
	if !ok {
		return 0, fmt.Errorf("memory: invalid catch_up cursor %q (want v1:<rowid>)", raw)
	}
	v, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("memory: invalid catch_up cursor %q", raw)
	}
	return v, nil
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
	return catchUpCursorKVPrefix + c + ":" + sid
}

func (s *Service) loadCatchUpCursor(clientID, sessionID string) (int64, bool) {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return 0, false
	}
	var cur persistedCatchUpCursor
	ok, err := s.db.GetJSON(catchUpSessionKey(clientID, sessionID), &cur)
	if err != nil || !ok {
		return 0, false
	}
	return cur.RowID, true
}

func (s *Service) saveCatchUpCursor(clientID, sessionID, shard string, rowID int64) {
	if s == nil || s.db == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	key := catchUpSessionKey(clientID, sessionID)
	now := time.Now().Unix()
	_ = s.db.SetJSON(key, persistedCatchUpCursor{
		RowID:     rowID,
		UpdatedAt: now,
		Memory:    strings.TrimSpace(shard),
	})

	// Bounded LRU session index so KV never grows unbounded.
	var idx map[string]int64
	_, _ = s.db.GetJSON(catchUpCursorIndexKey, &idx)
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
	_ = s.db.SetJSON(catchUpCursorIndexKey, idx)
}

func (s *Service) resolveCatchUpStartCursor(in CatchUpInput) (int64, string, error) {
	if strings.TrimSpace(in.SinceCursor) != "" {
		parsed, err := ParseCatchUpCursor(in.SinceCursor)
		if err != nil {
			return 0, "", err
		}
		return parsed, FormatCatchUpCursor(parsed), nil
	}
	if strings.TrimSpace(in.SessionID) != "" {
		if saved, ok := s.loadCatchUpCursor(in.ClientID, in.SessionID); ok {
			return saved, FormatCatchUpCursor(saved), nil
		}
	}
	return 0, "", nil
}

// CatchUp returns chronological verified state changes, supersessions, contradictions, and
// completed action receipts committed after the caller's cursor while strictly enforcing
// Cedar + CLKA (L25 vs L80 Only Me) clearance boundaries.
func (s *Service) CatchUp(ctx context.Context, in CatchUpInput) (*CatchUpResult, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("memory: store unavailable")
	}
	shard := strings.TrimSpace(in.Memory)
	if shard != "" {
		if err := ValidateShardName(shard, false); err != nil {
			return nil, err
		}
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultCatchUpLimit
	}
	limit = min(limit, maxCatchUpLimit)

	afterRowID, prevCursor, err := s.resolveCatchUpStartCursor(in)
	if err != nil {
		return nil, err
	}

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

	// Fetch a bounded oversample so unauthorized L80 rows or self-filtered rows do not starve limit.
	fetchLimit := min(limit*4+1, 401)
	rows, maxRowID, err := s.db.ListFragmentsAfterRowID(afterRowID, shard, fetchLimit)
	if err != nil {
		return nil, err
	}

	fctx := catchUpFilterCtx{
		polText:     polText,
		principal:   principal,
		openOpts:    openPlaintextOpts{principal: principal, callerPub: callerPub},
		excludeSelf: in.ExcludeSelfAgent,
		selfNorm:    core.NormalizeDockClientID(in.ClientID),
	}
	events := make([]CatchUpEvent, 0, min(len(rows), limit))
	advancedRowID := afterRowID
	hasMore := false

	for _, item := range rows {
		if len(events) >= limit {
			hasMore = true
			break
		}
		advancedRowID = max(advancedRowID, item.RowID)
		ev, ok := s.buildCatchUpEvent(ctx, item, fctx)
		if !ok {
			continue
		}
		events = append(events, ev)
	}

	if !hasMore && maxRowID > advancedRowID {
		advancedRowID = maxRowID
	}
	advance := strings.TrimSpace(in.SessionID) != ""
	if in.AdvanceCursor != nil {
		advance = *in.AdvanceCursor
	}
	if advance && strings.TrimSpace(in.SessionID) != "" {
		s.saveCatchUpCursor(in.ClientID, in.SessionID, shard, advancedRowID)
	}

	return &CatchUpResult{
		Cursor:     FormatCatchUpCursor(advancedRowID),
		PrevCursor: prevCursor,
		HasMore:    hasMore,
		Count:      len(events),
		SessionID:  strings.TrimSpace(in.SessionID),
		ClientID:   strings.TrimSpace(in.ClientID),
		Events:     events,
		TruthNote:  reasoning.TruthNote,
	}, nil
}

type catchUpFilterCtx struct {
	polText     string
	principal   policy.Principal
	openOpts    openPlaintextOpts
	excludeSelf bool
	selfNorm    string
}

func (s *Service) buildCatchUpEvent(ctx context.Context, item store.FragmentWithRowID, fctx catchUpFilterCtx) (CatchUpEvent, bool) {
	r := item.Record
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
	return CatchUpEvent{
		Shard:         r.Shard,
		Seq:           r.Seq,
		RowID:         item.RowID,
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
	case meta.changeKind == "new" && meta.originDevice != "":
		meta.changeKind = "remote_sync"
	}
	return meta
}
