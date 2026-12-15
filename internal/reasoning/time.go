package reasoning

import (
	"fmt"
	"strconv"
	"strings"
)

// AppendConsensusTimeAtoms appends deterministic Mangle ground atoms:
//   - string-compatible `consensus_time(Ref, "Tc").` & `consensus_height(Ref, "H").`
//   - integer-typed `consensus_time_unix(Ref, Tc).` & `consensus_block_height(Ref, H).`
//   - per-fact temporal index `fact_at(AtomText, Tc).` for every non-reserved ground fact in text (§12).
func AppendConsensusTimeAtoms(ref FragmentRef, blockHeight int64, consensusUnix int64, text string) string {
	if blockHeight <= 0 && consensusUnix <= 0 {
		return text
	}
	tc := ConsensusTimeForAnchor(blockHeight, consensusUnix)
	refKey := strconv.Quote(fmt.Sprintf("%s#%d", ref.Shard, ref.Seq))
	tcStrAtom := fmt.Sprintf("consensus_time(%s, %s).", refKey, strconv.Quote(strconv.FormatInt(tc, 10)))
	hStrAtom := fmt.Sprintf("consensus_height(%s, %s).", refKey, strconv.Quote(strconv.FormatInt(blockHeight, 10)))
	tcIntAtom := fmt.Sprintf("consensus_time_unix(%s, %d).", refKey, tc)
	hIntAtom := fmt.Sprintf("consensus_block_height(%s, %d).", refKey, blockHeight)

	var extra []string
	extra = append(extra, tcStrAtom, hStrAtom, tcIntAtom, hIntAtom)
	for line := range strings.SplitSeq(text, "\n") {
		if atom, ok := ParseGroundFact(line); ok && !IsReservedSystemPredicate(atom.Predicate.Symbol) {
			extra = append(extra, fmt.Sprintf("fact_at(%s, %d).", strconv.Quote(atom.String()), tc))
		} else if tr, okT := ParseNTripleLine(line); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				for _, a := range atoms {
					extra = append(extra, fmt.Sprintf("fact_at(%s, %d).", strconv.Quote(a), tc))
				}
			}
		}
	}
	trimmed := strings.TrimRight(text, "\n")
	suffix := strings.Join(extra, "\n")
	if trimmed == "" {
		return suffix
	}
	return trimmed + "\n" + suffix
}
