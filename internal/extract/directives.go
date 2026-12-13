package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/policy"
)

const (
	// PersonalSpace is the canonical Space for durable cross-project user preferences and identity facts.
	PersonalSpace = "personal"
	// MaxAutoDirectivesPerSession caps automatic directive capture per session to prevent noise pollution.
	MaxAutoDirectivesPerSession = 5
	// AutoCaptureUndoGraceWindow holds auto-captured directives out of BSV batch anchoring for 5 minutes
	// so the user can undo accidental captures in 1 click before L1 notarization.
	AutoCaptureUndoGraceWindow = 5 * time.Minute
	// LockedLevel is the CLKA privilege tier for hard secrets auto-upgraded during extraction.
	LockedLevel = 80
	// PrivateLevel is the default CLKA privilege tier for normal extracted notes.
	PrivateLevel = 25
)

// DirectiveKind classifies the deterministic structural rule that matched a human directive.
type DirectiveKind string

const (
	KindExplicitRemember DirectiveKind = "explicit_remember"
	KindDecision         DirectiveKind = "decision"
	KindImperative       DirectiveKind = "imperative"
	KindIdentityFact     DirectiveKind = "identity_fact"
)

// ExtractedDirective is one zero-LLM, deduplicated human memory candidate extracted from a prompt or transcript.
type ExtractedDirective struct {
	Text      string        `json:"text"`
	Space     string        `json:"space"`
	Kind      DirectiveKind `json:"kind"`
	Class     string        `json:"class"`
	Level     int           `json:"level"`
	Locked    bool          `json:"locked,omitempty"`
	HasSecret bool          `json:"hasSecret,omitempty"`
	DedupKey  string        `json:"dedupKey"`
}

var (
	reLogTimestamp = regexp.MustCompile(`^\d{4}[-/]\d{2}[-/]\d{2}[T ]\d{2}:\d{2}:\d{2}`)
	reLogLevel     = regexp.MustCompile(`^(?i)(ERROR|WARN|WARNING|INFO|DEBUG|TRACE|FATAL|PANIC)\b[\s:\[\-]`)
	reStackLine    = regexp.MustCompile(`^(goroutine \d+ \[|Traceback \(most recent call last\):|at [A-Za-z0-9_.$]+\(|File ".*", line \d+|\S+\.go:\d+\s+\+0x[0-9a-fA-F]+)`)
	reExplicitSave = regexp.MustCompile(`^(?i)(?:please\s+)?(?:remember(?:\s+that)?|save\s+(?:this\s+)?note|note\s+to\s+self|keep\s+in\s+mind|don'?t\s+forget(?:\s+that)?)\s*[:,\-]?\s+(.+)$`)
	reDecision     = regexp.MustCompile(`^(?i)(?:(?:architecture\s+)?decision|adr(?:-\d+)?)\s*[:\-]\s*(.+)$`)
	reWeDecided    = regexp.MustCompile(`^(?i)(?:we\s+(?:decided|agreed|standardized)\s+(?:to|on)\s+.+)$`)
	reImperative   = regexp.MustCompile(`^(?i)(?:please\s+)?(always\s+\S.+|never\s+\S.+|do\s+not\s+ever\s+\S.+|prefer\s+\S.+\s+(?:over|instead\s+of)\s+\S.+)$`)
	reIdentity     = regexp.MustCompile(`^(?i)(my\s+(?:name|timezone|time\s+zone|role|title|handle|email|github|preferred\s+language|editor|os)\s+is\s+\S.+|i\s+(?:live|work)\s+in\s+\S.+|i\s+prefer\s+\S.+)$`)
	reProjectFact  = regexp.MustCompile(`^(?i)(our\s+(?:production|staging|main|primary|api|database|repo|monorepo|ci|release)\s+\S.+\s+(?:runs\s+on|uses|requires|lives\s+in|is\s+hosted\s+on)\s+\S.+)$`)
	reQuestionLead = regexp.MustCompile(`^(?i)(what|why|how|when|where|who|which|can\s+you|could\s+you|would\s+you|should\s+(?:i|we)|is\s+(?:it|there|this)|are\s+(?:we|you|there)|do\s+you|did\s+(?:we|you))\b`)
	reRepoSpecific = regexp.MustCompile(`(?i)(\./|\.\./|[a-z0-9_-]+/[a-z0-9_.-]+\.(?:go|ts|tsx|js|py|rs|svelte|md|sql|toml|yaml|yml|json)|internal/|cmd/|pkg/|src/|package\s+[a-z0-9_]+)`)
)

// CanonicalDedupKey returns SHA256(space + "\x00" + canonical(text)) as 64-char lowercase hex.
func CanonicalDedupKey(space, text string) string {
	normSpace := strings.ToLower(strings.TrimSpace(space))
	if normSpace == "" {
		normSpace = PersonalSpace
	}
	canonText := strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(text)), " "))
	h := sha256.New()
	_, _ = h.Write([]byte(normSpace))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(canonText))
	return hex.EncodeToString(h.Sum(nil))
}

// StripNonDirectiveBlocks removes fenced code blocks, Markdown blockquotes, indented code blocks,
// unified diff headers, and log/stack-trace lines before directive matching.
func StripNonDirectiveBlocks(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceMarker string

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if !inFence {
				inFence = true
				fenceMarker = marker
			} else if marker == fenceMarker {
				inFence = false
				fenceMarker = ""
			}
			continue
		}
		if inFence || trimmed == "" {
			continue
		}
		// Skip indented code blocks (4+ leading spaces or leading tab).
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		// Skip Markdown blockquotes, headings, HTML comments, and diff hunks.
		if strings.HasPrefix(trimmed, ">") ||
			strings.HasPrefix(trimmed, "#") ||
			strings.HasPrefix(trimmed, "<!--") ||
			strings.HasPrefix(trimmed, "@@ ") ||
			strings.HasPrefix(trimmed, "+++ ") ||
			strings.HasPrefix(trimmed, "--- ") {
			continue
		}
		if isLogOrStackLine(trimmed) {
			continue
		}
		// Strip list bullet prefix ("- ", "* ") while keeping content.
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			trimmed = strings.TrimSpace(trimmed[2:])
		}
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isLogOrStackLine(s string) bool {
	return reLogTimestamp.MatchString(s) || reLogLevel.MatchString(s) || reStackLine.MatchString(s)
}

type classifiedCandidate struct {
	text  string
	space string
	kind  DirectiveKind
	class string
}

func classifyCandidateLine(line, projectSpace string) (classifiedCandidate, bool) {
	if strings.Contains(line, "?") || len(line) < 10 || len(line) > 600 {
		return classifiedCandidate{}, false
	}
	proj := strings.TrimSpace(projectSpace)
	if proj == "" {
		proj = PersonalSpace
	}

	if m := reExplicitSave.FindStringSubmatch(line); len(m) == 2 {
		body := strings.TrimSpace(m[1])
		if len(body) < 6 || strings.Contains(body, "?") {
			return classifiedCandidate{}, false
		}
		target := proj
		if reIdentity.MatchString(body) && !reRepoSpecific.MatchString(body) {
			target = PersonalSpace
		}
		return classifiedCandidate{text: body, space: target, kind: KindExplicitRemember, class: "general"}, true
	}
	if reQuestionLead.MatchString(line) {
		return classifiedCandidate{}, false
	}
	if m := reDecision.FindStringSubmatch(line); len(m) == 2 {
		body := strings.TrimSpace(m[1])
		if len(body) >= 8 {
			return classifiedCandidate{text: "DECISION: " + body, space: proj, kind: KindDecision, class: "decision"}, true
		}
	}
	if reWeDecided.MatchString(line) {
		return classifiedCandidate{text: line, space: proj, kind: KindDecision, class: "decision"}, true
	}
	if m := reImperative.FindStringSubmatch(line); len(m) == 2 {
		body := strings.TrimSpace(m[1])
		target := PersonalSpace
		if proj != PersonalSpace && reRepoSpecific.MatchString(body) {
			target = proj
		}
		return classifiedCandidate{text: body, space: target, kind: KindImperative, class: "preference"}, true
	}
	if reIdentity.MatchString(line) {
		return classifiedCandidate{text: line, space: PersonalSpace, kind: KindIdentityFact, class: "identity"}, true
	}
	if reProjectFact.MatchString(line) {
		return classifiedCandidate{text: line, space: proj, kind: KindIdentityFact, class: "architecture"}, true
	}
	return classifiedCandidate{}, false
}

// ExtractDirectives deterministically extracts up to MaxAutoDirectivesPerSession deduplicated human
// directives from user prompts/messages, auto-upgrading any hard secret to Locked L80 via policy.Scrub.
func ExtractDirectives(rawText, defaultProjectSpace string) []ExtractedDirective {
	return ExtractDirectivesWithSeen(rawText, defaultProjectSpace, nil, MaxAutoDirectivesPerSession)
}

// ExtractDirectivesWithSeen extracts directives while sharing a per-session deduplication set and cap.
func ExtractDirectivesWithSeen(rawText, defaultProjectSpace string, seen map[string]bool, maxItems int) []ExtractedDirective {
	if maxItems <= 0 {
		maxItems = MaxAutoDirectivesPerSession
	}
	if seen == nil {
		seen = make(map[string]bool)
	}
	lines := StripNonDirectiveBlocks(rawText)
	var out []ExtractedDirective
	for _, line := range lines {
		if len(out) >= maxItems {
			break
		}
		cand, ok := classifyCandidateLine(line, defaultProjectSpace)
		if !ok {
			continue
		}
		dk := CanonicalDedupKey(cand.space, cand.text)
		if seen[dk] {
			continue
		}
		seen[dk] = true

		sr := policy.Scrub(cand.text)
		hasSecret := sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0
		lvl := PrivateLevel
		if hasSecret {
			lvl = LockedLevel
		}
		out = append(out, ExtractedDirective{
			Text:      cand.text,
			Space:     cand.space,
			Kind:      cand.kind,
			Class:     cand.class,
			Level:     lvl,
			Locked:    hasSecret,
			HasSecret: hasSecret,
			DedupKey:  dk,
		})
	}
	return out
}

// PendingCaptureEntry tracks a newly auto-captured directive during its 5-minute pre-anchor Undo grace window.
type PendingCaptureEntry struct {
	ID         string             `json:"id"`
	SessionID  string             `json:"sessionId"`
	Directive  ExtractedDirective `json:"directive"`
	CapturedAt time.Time          `json:"capturedAt"`
	ExpiresAt  time.Time          `json:"expiresAt"`
	NoteSeq    int64              `json:"noteSeq,omitempty"`
}

// GraceQueue manages the 5-minute pre-anchor Undo grace window and per-session <=5 cap for auto-captured directives.
type GraceQueue struct {
	mu          sync.Mutex
	graceWindow time.Duration
	entries     map[string]*PendingCaptureEntry // id -> entry
	sessionSeen map[string]map[string]bool      // sessionID -> dedupKey -> true
	sessionCnt  map[string]int                  // sessionID -> active+committed count
}

// NewGraceQueue creates a pre-anchor Undo grace queue (defaults to AutoCaptureUndoGraceWindow = 5m).
func NewGraceQueue(window time.Duration) *GraceQueue {
	if window <= 0 {
		window = AutoCaptureUndoGraceWindow
	}
	return &GraceQueue{
		graceWindow: window,
		entries:     make(map[string]*PendingCaptureEntry),
		sessionSeen: make(map[string]map[string]bool),
		sessionCnt:  make(map[string]int),
	}
}

// StageText extracts directives from rawText for sessionID, enforcing the per-session <=5 cap and
// registering each new capture in the 5-minute Undo grace window.
func (q *GraceQueue) StageText(sessionID, rawText, projectSpace string) []PendingCaptureEntry {
	q.mu.Lock()
	defer q.mu.Unlock()

	if sessionID == "" {
		sessionID = "default"
	}
	rem := MaxAutoDirectivesPerSession - q.sessionCnt[sessionID]
	if rem <= 0 {
		return nil
	}
	seen := q.sessionSeen[sessionID]
	if seen == nil {
		seen = make(map[string]bool)
		q.sessionSeen[sessionID] = seen
	}
	dirs := ExtractDirectivesWithSeen(rawText, projectSpace, seen, rem)
	if len(dirs) == 0 {
		return nil
	}
	now := time.Now()
	staged := make([]PendingCaptureEntry, 0, len(dirs))
	for _, d := range dirs {
		id := sessionID + ":" + d.DedupKey[:16]
		ent := &PendingCaptureEntry{
			ID:         id,
			SessionID:  sessionID,
			Directive:  d,
			CapturedAt: now,
			ExpiresAt:  now.Add(q.graceWindow),
		}
		q.entries[id] = ent
		q.sessionCnt[sessionID]++
		staged = append(staged, *ent)
	}
	return staged
}

// RegisterDirective stages an already-extracted directive into the 5-minute Undo grace queue
// if the session is still under MaxAutoDirectivesPerSession and has not already captured DedupKey.
func (q *GraceQueue) RegisterDirective(sessionID string, d ExtractedDirective) (PendingCaptureEntry, bool) {
	if q == nil {
		return PendingCaptureEntry{}, false
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if sessionID == "" {
		sessionID = "default"
	}
	if q.sessionCnt[sessionID] >= MaxAutoDirectivesPerSession {
		return PendingCaptureEntry{}, false
	}
	if d.DedupKey == "" {
		d.DedupKey = CanonicalDedupKey(d.Space, d.Text)
	}
	seen := q.sessionSeen[sessionID]
	if seen == nil {
		seen = make(map[string]bool)
		q.sessionSeen[sessionID] = seen
	}
	if seen[d.DedupKey] {
		return PendingCaptureEntry{}, false
	}
	seen[d.DedupKey] = true
	now := time.Now()
	id := sessionID + ":" + d.DedupKey[:min(len(d.DedupKey), 16)]
	ent := &PendingCaptureEntry{
		ID:         id,
		SessionID:  sessionID,
		Directive:  d,
		CapturedAt: now,
		ExpiresAt:  now.Add(q.graceWindow),
	}
	q.entries[id] = ent
	q.sessionCnt[sessionID]++
	return *ent, true
}

// ListActive returns a snapshot of all pending auto-captured directives still inside their 5-minute Undo window.
func (q *GraceQueue) ListActive() []PendingCaptureEntry {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	var out []PendingCaptureEntry
	for id, ent := range q.entries {
		if !now.Before(ent.ExpiresAt) {
			delete(q.entries, id)
			continue
		}
		out = append(out, *ent)
	}
	return out
}

// BindNoteSeq attaches the persisted SQLite fragment Seq to a staged capture so Undo can tombstone/remove it
// and AnchorShard knows not to anchor it until ExpiresAt.
func (q *GraceQueue) BindNoteSeq(captureID string, seq int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if ent, ok := q.entries[captureID]; ok {
		ent.NoteSeq = seq
	}
}

// Undo cancels a pending auto-captured directive if its 5-minute pre-anchor grace window has not yet elapsed.
// Returns the cancelled entry and true on success, or false if unknown or already matured past the grace window.
func (q *GraceQueue) Undo(captureID string) (PendingCaptureEntry, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	ent, ok := q.entries[captureID]
	if !ok {
		return PendingCaptureEntry{}, false
	}
	if !time.Now().Before(ent.ExpiresAt) {
		delete(q.entries, captureID)
		return PendingCaptureEntry{}, false
	}
	out := *ent
	delete(q.entries, captureID)
	if q.sessionCnt[ent.SessionID] > 0 {
		q.sessionCnt[ent.SessionID]--
	}
	if seen := q.sessionSeen[ent.SessionID]; seen != nil {
		delete(seen, ent.Directive.DedupKey)
	}
	return out, true
}

// DrainMatured returns and removes all staged captures whose 5-minute pre-anchor grace window has elapsed,
// making them eligible for BSV batch notarization.
func (q *GraceQueue) DrainMatured() []PendingCaptureEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	var matured []PendingCaptureEntry
	for id, ent := range q.entries {
		if !now.Before(ent.ExpiresAt) {
			matured = append(matured, *ent)
			delete(q.entries, id)
		}
	}
	return matured
}

// IsNoteHeldFromAnchor reports whether (space, seq) is currently inside its 5-minute Undo grace window.
func (q *GraceQueue) IsNoteHeldFromAnchor(space string, seq int64) bool {
	if q == nil || seq <= 0 {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	for id, ent := range q.entries {
		if !now.Before(ent.ExpiresAt) {
			delete(q.entries, id)
			continue
		}
		if strings.EqualFold(ent.Directive.Space, space) && ent.NoteSeq == seq {
			return true
		}
	}
	return false
}
