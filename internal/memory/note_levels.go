package memory

// Note access levels for user-facing writes (CLI `remember`, MCP `remember`, REST, hooks, dashboard).
//
// Two orthogonal axes (see master plan Q2):
//   - Storage privacy: whether a note is CLKA-encrypted at rest (len(ciphertext) != 0). Controlled by Public.
//   - Agent clearance: which docked app may decrypt & recall it. Controlled by Level.
//
// User-facing model: every note is Private by default (visible to the AI apps you've connected) and can be
// Locked (hidden from apps until explicitly unlocked for a limited time). There is no "Shareable" storage
// tier — sharing happens only through an explicit Memory Pack export.
const (
	// DefaultPrivateNoteLevel is the clearance level for ordinary private notes: readable by docked apps
	// (default docked-app clearance 25), never by unauthenticated L0 API callers.
	DefaultPrivateNoteLevel = 25

	// LockedNoteLevel is the clearance level for Locked notes (formerly "Only Me"): readable only by the
	// owner/operator or apps holding a time-limited Locked grant.
	LockedNoteLevel = 80
)

// ResolveUserNoteLevel picks the effective clearance level for a user-facing write.
//
//   - locked                  → LockedNoteLevel (never lowered by an explicit level).
//   - explicitLevel > 0       → explicitLevel (dashboard / ingest / repo tools that choose a level).
//   - public or Borg group    → 0 (plaintext public notes and group-sealed notes keep legacy semantics).
//   - otherwise               → DefaultPrivateNoteLevel.
func ResolveUserNoteLevel(explicitLevel int, public bool, borgGroup string, locked bool) int {
	if locked {
		if explicitLevel > LockedNoteLevel {
			return explicitLevel
		}
		return LockedNoteLevel
	}
	if explicitLevel > 0 {
		return explicitLevel
	}
	if public || borgGroup != "" {
		return 0
	}
	return DefaultPrivateNoteLevel
}
