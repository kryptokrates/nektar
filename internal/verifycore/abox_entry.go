package verifycore

import (
	"strconv"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// BuildABoxEntryFromGroundAtom constructs a canonical abox.ABoxEntry for any ground Mangle atom,
// encoding fixed-width 8-byte big-endian epochs for `asserted_fact/3` and `retracted_key/2`.
func BuildABoxEntryFromGroundAtom(tier int, atomStr, factHDP string) abox.ABoxEntry {
	atom, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return abox.ABoxEntry{
			Tier:      tier,
			Predicate: "unknown",
			OrderKey:  abox.BuildABoxOrderKey("unknown", atomStr),
			Atom:      atomStr,
			FactHDP:   factHDP,
		}
	}
	pred := atom.Predicate.Symbol
	args := make([]string, len(atom.Args))
	for i, a := range atom.Args {
		args[i] = a.String()
	}
	if pred == "asserted_fact" && len(atom.Args) == 3 {
		if ep, err := strconv.ParseUint(args[2], 10, 64); err == nil {
			return abox.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  abox.BuildRevisionOrderKey(pred, trimQuotes(args[0]), ep, trimQuotes(args[1])),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	if pred == "retracted_key" && len(atom.Args) == 2 {
		if ep, err := strconv.ParseUint(args[1], 10, 64); err == nil {
			return abox.ABoxEntry{
				Tier:      tier,
				Predicate: pred,
				OrderKey:  abox.BuildRevisionOrderKey(pred, trimQuotes(args[0]), ep, ""),
				Atom:      atom.String(),
				FactHDP:   factHDP,
			}
		}
	}
	return abox.ABoxEntry{
		Tier:      tier,
		Predicate: pred,
		OrderKey:  abox.BuildABoxOrderKey(pred, args...),
		Atom:      atom.String(),
		FactHDP:   factHDP,
	}
}

func trimQuotes(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}
