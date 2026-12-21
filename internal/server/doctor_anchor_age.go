package server

import (
	"fmt"
	"time"
)

// anchorStuckAfter is how long a pending (not yet broadcast) anchor batch may wait before doctor
// reports it as stuck. Normal batches broadcast within seconds and settle after ~settleDepth blocks.
const anchorStuckAfter = 2 * time.Hour

// doctorAnchorAgeCheck classifies in-flight anchors by age so a healthy node is not flagged amber
// while Bitcoin is simply settling ("silence by design"). oldestPendingUnix is the CreatedAt (unix
// seconds) of the oldest pending batch, or 0 when unknown / only broadcast batches remain.
func doctorAnchorAgeCheck(pending, unsettled int, oldestPendingUnix int64, settleDepth int, now time.Time) (DoctorCheck, string) {
	total := pending + unsettled
	var age time.Duration
	if oldestPendingUnix > 0 {
		age = now.Sub(time.Unix(oldestPendingUnix, 0))
		if age < 0 {
			age = 0
		}
	}
	if pending > 0 && age >= anchorStuckAfter {
		return DoctorCheck{
				Name:   "anchors",
				Status: "amber",
				Detail: fmt.Sprintf("%d anchor batch(es) stuck for %s (%d pending, %d broadcast awaiting %d blocks)", total, age.Round(time.Minute), pending, unsettled, settleDepth),
			},
			"Retry stuck anchors: restart the engine once (`nektar down` then `nektar up`); startup re-broadcasts pending batches automatically."
	}
	var detail string
	switch {
	case pending > 0 && oldestPendingUnix > 0:
		detail = fmt.Sprintf("%d anchor batch(es) settling normally (oldest %s; %d pending, %d broadcast; Bitcoin needs ~%d blocks)", total, age.Round(time.Second), pending, unsettled, settleDepth)
	case pending > 0:
		detail = fmt.Sprintf("%d anchor batch(es) waiting to settle (%d pending, %d broadcast; Bitcoin needs ~%d blocks)", total, pending, unsettled, settleDepth)
	default:
		detail = fmt.Sprintf("%d broadcast anchor(s) awaiting mined BUMP (Bitcoin needs ~%d blocks)", unsettled, settleDepth)
	}
	return DoctorCheck{Name: "anchors", Status: "green", Detail: detail}, ""
}
