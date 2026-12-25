package adherence_test

import (
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

const m = time.Minute

func TestJudgeBoundaries(t *testing.T) {
	type want struct {
		status      adherence.Status
		late, early int
	}
	cases := []struct {
		name   string
		starts []time.Duration // offsets from the scheduled start
		ends   []time.Duration // offsets from the scheduled end
		now    time.Duration   // offset from the scheduled start
		want   want
	}{
		{"before the window", nil, nil, -3 * time.Hour, want{adherence.Pending, 0, 0}},
		{"at the window start, nobody yet", nil, nil, 0, want{adherence.Pending, 0, 0}},
		{"no show one second before the limit", nil, nil, 60*m - time.Second, want{adherence.Pending, 0, 0}},
		{"no show exactly at no_show_after", nil, nil, 60 * m, want{adherence.NoShow, 0, 0}},
		{"no show later", nil, nil, 5 * time.Hour, want{adherence.NoShow, 0, 0}},
		{"on time at the start", []time.Duration{0}, nil, 0, want{adherence.OnTime, 0, 0}},
		{"on time early", []time.Duration{-90 * m}, nil, 0, want{adherence.OnTime, 0, 0}},
		{"on time exactly the grace", []time.Duration{10 * m}, nil, 11 * m, want{adherence.OnTime, 10, 0}},
		{"late one minute over the grace", []time.Duration{11 * m}, nil, 12 * m, want{adherence.Late, 11, 0}},
		{"late a second over the grace", []time.Duration{10*m + time.Second}, nil, 11 * m, want{adherence.Late, 10, 0}},
		{"late after the no show limit", []time.Duration{90 * m}, nil, 2 * time.Hour, want{adherence.Late, 90, 0}},
		{"full shift, end exactly the tolerance early", []time.Duration{0}, []time.Duration{-10 * m}, 9 * time.Hour, want{adherence.OnTime, 0, 10}},
		{"early leave one minute over the tolerance", []time.Duration{0}, []time.Duration{-11 * m}, 9 * time.Hour, want{adherence.EarlyLeave, 0, 11}},
		{"end on the scheduled end", []time.Duration{0}, []time.Duration{0}, 9 * time.Hour, want{adherence.OnTime, 0, 0}},
		{"end after the scheduled end", []time.Duration{0}, []time.Duration{30 * m}, 9 * time.Hour, want{adherence.OnTime, 0, 0}},
		{"late beats early leave", []time.Duration{30 * m}, []time.Duration{-60 * m}, 9 * time.Hour, want{adherence.Late, 30, 60}},
		{"the first start counts", []time.Duration{5 * m, 40 * m}, nil, time.Hour, want{adherence.OnTime, 5, 0}},
		{"the last end counts", []time.Duration{0}, []time.Duration{-120 * m, -5 * m}, 9 * time.Hour, want{adherence.OnTime, 0, 5}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := adherence.Facts{}
			for _, d := range c.starts {
				f.Starts = append(f.Starts, at(d))
			}
			for _, d := range c.ends {
				f.Ends = append(f.Ends, t0End.Add(d))
			}
			v := adherence.Judge(t0, t0End, f, at(c.now), cfg)
			if v.Status != c.want.status || v.MinutesLate != c.want.late || v.MinutesEarly != c.want.early {
				t.Fatalf("got %s late %d early %d, want %+v", v.Status, v.MinutesLate, v.MinutesEarly, c.want)
			}
			if (len(c.starts) > 0) != (v.StartedAt != nil) || (len(c.ends) > 0) != (v.EndedAt != nil) {
				t.Fatalf("started_at %v ended_at %v for %d starts and %d ends", v.StartedAt, v.EndedAt, len(c.starts), len(c.ends))
			}
		})
	}
}

func TestJudgeKeepsTheFirstStartAndTheLastEnd(t *testing.T) {
	f := adherence.Facts{Starts: []time.Time{at(30 * m), at(5 * m), at(20 * m)}, Ends: []time.Time{t0End.Add(-time.Hour), t0End.Add(-5 * m), t0End.Add(-30 * m)}}
	v := adherence.Judge(t0, t0End, f, t0End, cfg)
	if !v.StartedAt.Equal(at(5*m)) || !v.EndedAt.Equal(t0End.Add(-5*m)) {
		t.Fatalf("started %v ended %v", v.StartedAt, v.EndedAt)
	}
}

func TestJudgeZeroMinuteShift(t *testing.T) {
	v := adherence.Judge(t0, t0, adherence.Facts{Starts: []time.Time{t0}, Ends: []time.Time{t0}}, t0, cfg)
	if v.Status != adherence.OnTime || v.MinutesEarly != 0 {
		t.Fatalf("a shift of no length: %+v", v)
	}
	if v := adherence.Judge(t0, t0, adherence.Facts{}, t0, cfg); v.Status != adherence.Pending {
		t.Fatalf("before the limit: %+v", v)
	}
}

func TestJudgeAcrossMidnightAndDST(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tz database")
	}
	// the night shift 22:00 to 06:00 local on the night the clocks go forward (2026-03-08): 7 real hours, crossing midnight
	s := time.Date(2026, 3, 7, 22, 0, 0, 0, ny)
	e := time.Date(2026, 3, 8, 6, 0, 0, 0, ny)
	if e.Sub(s) != 7*time.Hour {
		t.Fatalf("the fixture is not the DST night: %v", e.Sub(s))
	}
	f := adherence.Facts{Starts: []time.Time{s.Add(9 * m)}, Ends: []time.Time{e.Add(-11 * m)}}
	v := adherence.Judge(s, e, f, e, cfg)
	if v.Status != adherence.EarlyLeave || v.MinutesEarly != 11 || v.MinutesLate != 9 {
		t.Fatalf("%+v", v)
	}
	if v := adherence.Judge(s, e, adherence.Facts{}, s.Add(60*m), cfg); v.Status != adherence.NoShow {
		t.Fatalf("no show across the offset change: %+v", v)
	}
}

func TestConfigValidate(t *testing.T) {
	h := time.Hour
	cases := []struct {
		name string
		c    adherence.Config
		ok   bool
	}{
		{"defaults", adherence.DefaultConfig(), true},
		{"the flag is not a limit", collecting(), true},
		{"zero grace and tolerance", adherence.Config{NoShowAfter: m}, true},
		{"all at the cap", adherence.Config{LateGrace: 8 * h, NoShowAfter: 8 * h, EarlyLeaveTolerance: 8 * h}, true},
		{"grace over the cap", adherence.Config{LateGrace: 8*h + 1, NoShowAfter: 8 * h, EarlyLeaveTolerance: m}, false},
		{"no show over the cap", adherence.Config{NoShowAfter: 8*h + 1}, false},
		{"tolerance over the cap", adherence.Config{NoShowAfter: m, EarlyLeaveTolerance: 8*h + 1}, false},
		{"no show before the grace", adherence.Config{LateGrace: 30 * m, NoShowAfter: 29 * m}, false},
		{"no show equal to the grace", adherence.Config{LateGrace: 30 * m, NoShowAfter: 30 * m}, true},
		{"no show zero", adherence.Config{}, false},
		{"negative grace", adherence.Config{LateGrace: -1, NoShowAfter: m}, false},
		{"negative tolerance", adherence.Config{NoShowAfter: m, EarlyLeaveTolerance: -1}, false},
	}
	for _, c := range cases {
		if err := c.c.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestStatus(t *testing.T) {
	for _, s := range []adherence.Status{adherence.Pending, adherence.OnTime, adherence.Late, adherence.NoShow, adherence.EarlyLeave, adherence.Cancelled} {
		if !s.Valid() {
			t.Errorf("%s", s)
		}
		if s.Missed() != (s == adherence.Late || s == adherence.NoShow) {
			t.Errorf("missed %s", s)
		}
	}
	if adherence.Status("x").Valid() || adherence.Status("").Valid() {
		t.Fatal("validity")
	}
}

func TestKind(t *testing.T) {
	if !adherence.Started.Valid() || !adherence.Ended.Valid() || adherence.Kind("x").Valid() {
		t.Fatal("validity")
	}
}

func TestKey(t *testing.T) {
	if !(adherence.Key{Shift: shiftA, Associate: ann}).Valid() || (adherence.Key{Shift: "x", Associate: ann}).Valid() || (adherence.Key{Shift: shiftA}).Valid() {
		t.Fatal("key validity")
	}
	a, b := adherence.Key{Shift: shiftA, Associate: "B"}, adherence.Key{Shift: shiftA, Associate: "C"}
	same := a
	if a.Compare(b) >= 0 || b.Compare(a) <= 0 || a.Compare(same) != 0 || (adherence.Key{Shift: shiftB, Associate: "A"}).Compare(a) <= 0 {
		t.Fatal("order of keys")
	}
}

func TestInfluences(t *testing.T) {
	lead, span := adherence.StartLead(), adherence.MaxPairSpan()
	cases := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"inside", at(time.Hour), true},
		{"exactly the lead before", t0.Add(-lead), true},
		{"a nanosecond before the lead", t0.Add(-lead - 1), false},
		{"exactly the span after the end", t0End.Add(span), true},
		{"a nanosecond after the span", t0End.Add(span + 1), false},
	}
	for _, c := range cases {
		if got := adherence.Influences(t0, t0End, c.at); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if adherence.Horizon() != 72*time.Hour {
		t.Fatal("the horizon is 72 hours")
	}
}

// Without the facts of the floor an absence proves nothing: no start is pending whatever the clock says. A start that is
// there is judged as ever, and so is an end.
func TestJudgeWithoutFactsCollectedNeverJudgesAnAbsence(t *testing.T) {
	off := adherence.DefaultConfig()
	if off.FactsCollected {
		t.Fatal("a deployment that collects nothing is the default")
	}
	for _, now := range []time.Time{t0, at(60 * m), at(24 * time.Hour), at(30 * 24 * time.Hour)} {
		if v := adherence.Judge(t0, t0End, adherence.Facts{}, now, off); v.Status != adherence.Pending {
			t.Errorf("no start at %v with nothing collected: %+v", now, v)
		}
	}
	if v := adherence.Judge(t0, t0End, adherence.Facts{}, at(60*m), cfg); v.Status != adherence.NoShow {
		t.Fatalf("the same row with the facts collected: %+v", v)
	}
	if v := adherence.Judge(t0, t0End, adherence.Facts{Starts: []time.Time{at(30 * m)}}, at(time.Hour), off); v.Status != adherence.Late || v.MinutesLate != 30 {
		t.Fatalf("a start that arrived is judged whatever the flag: %+v", v)
	}
}
