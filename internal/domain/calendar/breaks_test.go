package calendar_test

import (
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

func TestValidateBreaks(t *testing.T) {
	b := func(off, min int) calendar.PlannedBreak {
		return calendar.PlannedBreak{OffsetMinutes: off, Minutes: min}
	}
	cases := []struct {
		name    string
		breaks  []calendar.PlannedBreak
		length  int
		wantErr bool
	}{
		{"none", nil, 30, false},
		{"one in the middle", []calendar.PlannedBreak{b(120, 30)}, 480, false},
		{"one at the start", []calendar.PlannedBreak{b(0, 30)}, 480, false},
		{"ends exactly at the shift end", []calendar.PlannedBreak{b(450, 30)}, 480, false},
		{"ends one minute past the shift end", []calendar.PlannedBreak{b(451, 30)}, 480, true},
		{"shortest break", []calendar.PlannedBreak{b(10, 5)}, 480, false},
		{"break one minute too short", []calendar.PlannedBreak{b(10, 4)}, 480, true},
		{"longest break", []calendar.PlannedBreak{b(10, 240)}, 480, false},
		{"break one minute too long", []calendar.PlannedBreak{b(10, 241)}, 960, true},
		{"negative offset", []calendar.PlannedBreak{b(-1, 30)}, 480, true},
		{"break as long as the shift", []calendar.PlannedBreak{b(0, 240)}, 240, true},
		{"one break one minute short of the length", []calendar.PlannedBreak{b(0, 239)}, 240, false},
		{"one break as long as the length", []calendar.PlannedBreak{b(0, 60)}, 60, true},
		{"four breaks", []calendar.PlannedBreak{b(0, 10), b(20, 10), b(40, 10), b(60, 10)}, 480, false},
		{"five breaks", []calendar.PlannedBreak{b(0, 10), b(20, 10), b(40, 10), b(60, 10), b(80, 10)}, 480, true},
		{"touching breaks", []calendar.PlannedBreak{b(0, 10), b(10, 10)}, 480, true},
		{"one minute apart", []calendar.PlannedBreak{b(0, 10), b(11, 10)}, 480, false},
		{"out of order", []calendar.PlannedBreak{b(100, 10), b(0, 10)}, 480, true},
		{"overlapping", []calendar.PlannedBreak{b(0, 30), b(10, 10)}, 480, true},
		{"same offset", []calendar.PlannedBreak{b(10, 10), b(10, 10)}, 480, true},
	}
	for _, c := range cases {
		err := calendar.ValidateBreaks(c.breaks, c.length)
		if c.wantErr != errors.Is(err, calendar.ErrInvalidBreaks) || (!c.wantErr && err != nil) {
			t.Errorf("%s: ValidateBreaks = %v, wantErr %v", c.name, err, c.wantErr)
		}
	}
	want := "breaks must be at most 4, each 5..240 minutes, inside the shift, in order and apart, and shorter than the shift in total"
	if calendar.ErrInvalidBreaks.Error() != want {
		t.Errorf("message = %q", calendar.ErrInvalidBreaks)
	}
}
