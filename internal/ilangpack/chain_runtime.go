package ilangpack

import "github.com/kryptokrates/nektar/internal/ilangpack/chainrt"

// Re-export runtime chain tracker types and helpers from internal/ilangpack/chainrt
// so callers across internal/judge and cmd/nektar share one canonical zero-regex engine.
type (
	ChainRuntimeTracker = chainrt.ChainRuntimeTracker
	ChainEnrichInput    = chainrt.ChainEnrichInput
	ChainEnrichResult   = chainrt.EnrichResult
	GateObservation     = chainrt.GateObservation
	SubRuleDef          = chainrt.SubRuleDef
)

var (
	NewChainRuntimeTracker = chainrt.NewChainRuntimeTracker
	NormalizeAgentName     = chainrt.NormalizeAgentName
	NeedsZeroFundsCheck    = chainrt.NeedsZeroFundsCheck
	ExpandLawBookSubActions = chainrt.ExpandLawBookSubActions
)

func sanitizeHopVal(s string) string {
	return chainrt.SanitizeHopVal(s)
}

// SubRuleTitleSlug returns the canonical lowercase title slug of an OwnerCustomRule for `@title_slug` lookups.
func SubRuleTitleSlug(r OwnerCustomRule) string {
	return slugifyAlphaNumLower(customRuleToUnifiedItem(r).Title)
}
