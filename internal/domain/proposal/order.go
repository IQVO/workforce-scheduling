package proposal

import (
	"cmp"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// tally is what an associate already has in the window: the minutes and, for each day, how many shifts start on it.
type tally struct {
	minutes int
	days    map[shared.LocalDate]int
}

// load is the fairness of the ordering: the shifts every associate already has in the window, in this schedule, in the
// others, and the ones the proposal has added so far. It is only ever looked up, never walked.
type load struct {
	from, to shared.LocalDate
	by       map[shared.AssociateId]*tally
}

func newLoad(in Input, work *schedule.WorkSchedule) load {
	l := load{from: in.From, to: in.To, by: map[shared.AssociateId]*tally{}}
	for _, e := range work.Entries() {
		l.count(e.Associate, e.Date, e.Window.Minutes())
	}
	for _, who := range unique(in.Candidates) {
		for _, b := range in.Facts.Associates[who].Others {
			l.count(who, b.Date, b.Window.Minutes())
		}
	}
	return l
}

// count adds a shift that starts on the day when the day is in the window.
func (l load) count(who shared.AssociateId, date shared.LocalDate, minutes int) {
	if date.Before(l.from) || date.After(l.to) {
		return
	}
	t := l.by[who]
	if t == nil {
		t = &tally{days: map[shared.LocalDate]int{}}
		l.by[who] = t
	}
	t.minutes += minutes
	t.days[date]++
}

func (l load) add(who shared.AssociateId, shift schedule.ShiftFact) {
	l.count(who, shift.Date, shift.Window.Minutes())
}

func (l load) minutes(who shared.AssociateId) int {
	if t := l.by[who]; t != nil {
		return t.minutes
	}
	return 0
}

func (l load) onDay(who shared.AssociateId, date shared.LocalDate) int {
	if t := l.by[who]; t != nil {
		return t.days[date]
	}
	return 0
}

// ordered returns the candidates in the order they are tried in: the fewest minutes in the window first, then the fewest shifts on the
// day, then the associate id in byte order. The last key makes the order total, so it never depends on the order they came in.
func (l load) ordered(cands []shared.AssociateId, date shared.LocalDate) []shared.AssociateId {
	out := slices.Clone(cands)
	slices.SortFunc(out, func(a, b shared.AssociateId) int {
		return cmp.Or(
			cmp.Compare(l.minutes(a), l.minutes(b)),
			cmp.Compare(l.onDay(a, date), l.onDay(b, date)),
			cmp.Compare(a, b),
		)
	})
	return out
}
