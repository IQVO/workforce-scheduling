package flex_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
)

// An offer is expired from its closing instant (the window excludes it), only while it is OPEN, and the offer and the columns of
// a listing agree.
func TestAnOfferIsExpiredFromItsClosingInstantWhileItIsOpen(t *testing.T) {
	o := openVET(t, 2)
	closes := o.Window().Closes
	for name, tc := range map[string]struct {
		at   time.Time
		want bool
	}{
		"opened":              {now, false},
		"a nanosecond before": {closes.Add(-time.Nanosecond), false},
		"at the closing":      {closes, true},
		"a nanosecond after":  {closes.Add(time.Nanosecond), true},
	} {
		same(t, name+": offer", o.ExpiredAt(tc.at), tc.want)
		same(t, name+": columns", flex.SummaryExpiredAt(flex.StateOpen, closes, tc.at), tc.want)
		same(t, name+": filled columns", flex.SummaryExpiredAt(flex.StateFilled, closes, tc.at), false)
		same(t, name+": closed columns", flex.SummaryExpiredAt(flex.StateClosed, closes, tc.at), false)
	}
	if err := o.Withdraw(now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	same(t, "a closed offer", o.ExpiredAt(closes.Add(time.Hour)), false)
}
