package glasswall

const (
	// MaxLearnedEntries caps replayed learned-prefix observations in status views.
	MaxLearnedEntries = 200
)

// LearnedEntry records a single coarse, AST-verified safe command/path prefix observed while
// opt-in learn mode was active. Stored strictly as signed __access__ fragments with zero raw
// arguments, URLs, env vars, or secrets.
type LearnedEntry struct {
	Agent      string `json:"agent"`
	Space      string `json:"space"`
	ToolClass  string `json:"toolClass"`
	Prefix     string `json:"prefix"`
	Count      int    `json:"count"`
	LastAtUnix int64  `json:"lastAtUnix"`
}
