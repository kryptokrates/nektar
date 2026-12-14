//go:build !nektar_lite

package policy

import (
	"github.com/kryptokrates/nektar-core/guard"
)

// Re-export full-build security, scrubbing, Borg team, and denylist primitives from nektar-core/guard.
type (
	BorgDecision       = guard.BorgDecision
	BorgTeamAuthorizer = guard.BorgTeamAuthorizer
	BorgTeamConfig     = guard.BorgTeamConfig
	DenyList           = guard.DenyList
	DenyRule           = guard.DenyRule
	InboundScanResult  = guard.InboundScanResult
	ScrubResult        = guard.ScrubResult
	ScrubVerdict       = guard.ScrubVerdict
)

const (
	DefaultTakedownPolicyURL = guard.DefaultTakedownPolicyURL
	DenyKindTxID             = guard.DenyKindTxID
	DenyKindPubKey           = guard.DenyKindPubKey
	DenyKindHandle           = guard.DenyKindHandle
	DenyKindSHA256           = guard.DenyKindSHA256
	DenyKindRoot             = guard.DenyKindRoot
	ScrubClean               = guard.ScrubClean
	ScrubRedacted            = guard.ScrubRedacted
	ScrubBlocked             = guard.ScrubBlocked
)

var (
	BlindDenyEntry        = guard.BlindDenyEntry
	NormalizeDenyEntry    = guard.NormalizeDenyEntry
	SignDecisionReceipt   = guard.SignDecisionReceipt
	NewBorgTeamAuthorizer = guard.NewBorgTeamAuthorizer
	NewDenyList           = guard.NewDenyList
	NewDenyListFromEnv    = guard.NewDenyListFromEnv
	ScanInboundKnowledge  = guard.ScanInboundKnowledge
	Scrub                 = guard.Scrub
)
