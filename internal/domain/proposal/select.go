package proposal

import (
	"cmp"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Select cuts the qualified associates to the k that the ordering of the proposal would try first, the fewest minutes already
// scheduled in the window first and the associate id breaking a tie (an associate with no entry in minutes has none). It returns
// the ones kept, whether any were left out, and floor: the minutes of the best associate left out.
//
// The cut is exact for as long as the greedy stays above the floor. Every associate left out has at least floor minutes, and the
// greedy never puts one of them on a shift, so their minutes never change; an associate kept starts under floor or at it and only
// gains. So a gap whose tries all had fewer minutes than floor (when they were tried) was filled by the same associates the uncut
// greedy would have chosen, in the same order, and left the same refusals: Generate sets Truncated on the first try of an
// associate above the floor, or at it when it is not nothing (an associate with no minutes in the window has no shift on any day
// of it, so against the ones left out with none the first two keys tie and the id, which the cut kept the lowest of, decides), and
// on a gap that is still open after every kept associate was tried.
func Select(minutes map[shared.AssociateId]int, qualified []shared.AssociateId, k int) (kept []shared.AssociateId, cut bool, floor int) {
	ranked := slices.Clone(qualified)
	slices.SortFunc(ranked, func(a, b shared.AssociateId) int {
		return cmp.Or(cmp.Compare(minutes[a], minutes[b]), cmp.Compare(a, b))
	})
	ranked = slices.Compact(ranked)
	if k < 0 || len(ranked) <= k {
		return ranked, false, 0
	}
	return ranked[:k], true, minutes[ranked[k]]
}
