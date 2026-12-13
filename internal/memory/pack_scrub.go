package memory

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
)

// ErrPackContainsSecret is returned when an outbound .nkt Memory Pack would carry readable hard secrets
// (API keys, private keys, seed phrases, high-entropy tokens). Exports fail closed.
var ErrPackContainsSecret = errors.New("ERR_PACK_CONTAINS_SECRET")

// packScanReport lists readable outbound notes that tripped the deterministic scrubber.
//
// Plaintext is NEVER mutated in-flight: redacting a note inside an existing anchored leaf would break its
// offline proof (or, if the original ciphertext+key were shipped instead, leak the unredacted text).
// Callers must exclude flagged notes or commit a scrubbed superseding revision first.
type packScanReport struct {
	Blocked    []string // "<repo>#<seq> (rules)" or "blob:<path> (rules)" — hard secrets, export fails closed
	PIIFlagged []string // "<repo>#<seq>" or "blob:<path>" — PII detected; surfaced to the user, not mutated
}

// scanOutboundCapsule runs policy.Scrub over every plaintext-readable fragment and inline blob that would
// leave this machine inside capObj. Encrypted, forgotten, and redacted-stub content is skipped (unreadable
// to recipients).
func scanOutboundCapsule(repo string, capObj *memrepo.MemoryCapsule) packScanReport {
	var rep packScanReport
	if capObj == nil {
		return rep
	}
	for i := range capObj.Fragments {
		f := &capObj.Fragments[i]
		if f.Forgotten || len(f.Data) == 0 {
			continue
		}
		ref := fmt.Sprintf("%s#%d", repo, f.Seq)
		if core.NormalizeRecordClass(f.RecordClass) == core.RecordClassTrace {
			ct, err := core.DecodeCanonicalTransitionCBOR(f.Data)
			if err != nil {
				rep.Blocked = append(rep.Blocked, fmt.Sprintf("%s (corrupt-trace-cbor)", ref))
				continue
			}
			traceText := strings.Join(append([]string{ct.Summary, ct.ToolName, ct.Client}, ct.DerivedFromIDs...), "\n")
			classifyScrub(policy.Scrub(traceText), ref, &rep)
			continue
		}
		if !utf8.Valid(f.Data) {
			continue
		}
		classifyScrub(policy.Scrub(string(f.Data)), ref, &rep)
	}
	for _, b := range capObj.Blobs {
		if b.Redacted || b.Encrypted || b.LatticeEpoch > 0 || len(b.Inline) == 0 || !utf8.Valid(b.Inline) {
			continue
		}
		classifyScrub(policy.Scrub(string(b.Inline)), "blob:"+b.Path, &rep)
	}
	sort.Strings(rep.Blocked)
	sort.Strings(rep.PIIFlagged)
	rep.Blocked = dedupeSorted(rep.Blocked)
	rep.PIIFlagged = dedupeSorted(rep.PIIFlagged)
	return rep
}

func classifyScrub(sr policy.ScrubResult, ref string, rep *packScanReport) {
	switch {
	case sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0:
		rules := strings.Join(sr.BlockedRules, ",")
		if rules == "" {
			rules = "secret"
		}
		rep.Blocked = append(rep.Blocked, fmt.Sprintf("%s (%s)", ref, rules))
	case sr.Verdict == policy.ScrubRedacted || len(sr.Redactions) > 0:
		rep.PIIFlagged = append(rep.PIIFlagged, ref)
	}
}

func dedupeSorted(in []string) []string {
	if len(in) < 2 {
		return in
	}
	out := in[:1]
	for _, s := range in[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}

// errIfSecrets converts a scan report into a fail-closed export error.
func (r packScanReport) errIfSecrets() error {
	if len(r.Blocked) == 0 {
		return nil
	}
	const maxList = 8
	list := r.Blocked
	more := ""
	if len(list) > maxList {
		more = fmt.Sprintf(" (+%d more)", len(list)-maxList)
		list = list[:maxList]
	}
	return fmt.Errorf("%w: refusing to export %d note(s) containing secrets: %s%s — forget them (`nektar mem forget`) or save a scrubbed replacement with `nektar remember --supersedes <seq>` before exporting",
		ErrPackContainsSecret, len(r.Blocked), strings.Join(list, "; "), more)
}
