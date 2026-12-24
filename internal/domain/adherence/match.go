package adherence

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// Facts are the starts and the ends of the floor that belong to one assignment.
type Facts struct {
	Starts, Ends []time.Time
}

// order sorts attendance facts by instant, a start before an end of the same instant (an end pairs with the start
// just before it), then by id so that two facts of one instant keep one order whatever order they arrived in.
func order(evs []Attendance) []Attendance {
	out := slices.Clone(evs)
	slices.SortFunc(out, func(a, b Attendance) int {
		return cmp.Or(a.At.Compare(b.At), kindRank(a.Kind)-kindRank(b.Kind), strings.Compare(a.ID, b.ID))
	})
	return out
}

// startOwner returns the index in windows of the assignment a start at t belongs to, or -1. A start belongs to the
// window that contains it (start inclusive, end exclusive). A start before every window belongs to the window that
// begins next, when it begins within StartLead; a start that lies in no window and has no window within StartLead
// ahead (it came after the shift ended) belongs to none.
func startOwner(windows []Assignment, t time.Time) int {
	best := -1
	for i, w := range windows {
		if !t.Before(w.Start) && t.Before(w.End) {
			return i
		}
		if t.Before(w.Start) && w.Start.Sub(t) <= StartLead() && (best < 0 || w.Start.Before(windows[best].Start)) {
			best = i
		}
	}
	return best
}

// Match splits the attendance facts of ONE associate over the windows of the associate's assignments (the ones the
// calendar has not cancelled). A start goes to the assignment startOwner names. An end goes to the assignment of the
// start that comes right before it in time order, when no other fact lies between them and the start is at most
// MaxPairSpan older: the latest start with no end after it. An end that follows an end, or a start that matched no
// assignment, or comes after too long, belongs to no assignment. Only the order of the facts counts, never the order
// they arrived in. The result is parallel to windows.
func Match(windows []Assignment, evs []Attendance) []Facts {
	out := make([]Facts, len(windows))
	var prev Attendance
	var prevOwner int // meaningful while prev is a start
	for _, e := range order(evs) {
		switch e.Kind {
		case Started:
			o := startOwner(windows, e.At)
			if o >= 0 {
				out[o].Starts = append(out[o].Starts, e.At)
			}
			prev, prevOwner = e, o
		case Ended:
			if prev.Kind == Started && prevOwner >= 0 && e.At.Sub(prev.At) <= MaxPairSpan() {
				out[prevOwner].Ends = append(out[prevOwner].Ends, e.At)
			}
			prev = e
		}
	}
	return out
}

// kindRank puts a start before an end.
func kindRank(k Kind) int {
	if k == Started {
		return 0
	}
	return 1
}
