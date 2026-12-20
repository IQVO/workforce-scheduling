package shared_test

import (
	"errors"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestParseLocalDateAccepts(t *testing.T) {
	cases := []struct {
		in   string
		want shared.LocalDate
	}{
		{"2026-12-21", shared.LocalDate{Year: 2026, Month: time.December, Day: 21}},
		{"2000-01-01", shared.LocalDate{Year: 2000, Month: time.January, Day: 1}},
		{"2100-12-31", shared.LocalDate{Year: 2100, Month: time.December, Day: 31}},
		{"2024-02-29", shared.LocalDate{Year: 2024, Month: time.February, Day: 29}},
		{"2026-02-28", shared.LocalDate{Year: 2026, Month: time.February, Day: 28}},
		{"2026-04-30", shared.LocalDate{Year: 2026, Month: time.April, Day: 30}},
		{"2026-01-31", shared.LocalDate{Year: 2026, Month: time.January, Day: 31}},
	}
	for _, c := range cases {
		got, err := shared.ParseLocalDate(c.in)
		if err != nil || got != c.want || got.String() != c.in {
			t.Errorf("ParseLocalDate(%q) = %+v, %v", c.in, got, err)
		}
	}
}

func TestParseLocalDateRefuses(t *testing.T) {
	bad := []string{
		"", "2026-12-2", "2026-12-210", "2026/12/21", "2026-12/21", "2026/12-21", "26-12-2026", "2026-1-21 ", " 2026-12-21",
		"1999-12-31", "2101-01-01", "2026-00-10", "2026-13-10", "2026-12-00", "2026-12-32", "2026-02-29", "2100-02-29",
		"2026-04-31", "2026-06-31", "2026-+1-21", "2026-12-+1", "+026-12-21", "2026-1a-21", "2026-12-2x", "202a-12-21",
		"2026-12-21T", "２０２６-12-21", "2026-12-2\n",
	}
	for _, in := range bad {
		if _, err := shared.ParseLocalDate(in); !errors.Is(err, shared.ErrInvalidLocalDate) {
			t.Errorf("ParseLocalDate(%q) error = %v, want ErrInvalidLocalDate", in, err)
		}
	}
	want := "local date must be a real calendar day written YYYY-MM-DD, year 2000..2100"
	if shared.ErrInvalidLocalDate.Error() != want {
		t.Errorf("message = %q", shared.ErrInvalidLocalDate)
	}
}

func TestLocalDateValidBoundaries(t *testing.T) {
	d := func(y int, m time.Month, day int) shared.LocalDate {
		return shared.LocalDate{Year: y, Month: m, Day: day}
	}
	cases := []struct {
		date shared.LocalDate
		want bool
	}{
		{d(1999, 12, 31), false}, {d(2000, 1, 1), true}, {d(2100, 12, 31), true}, {d(2101, 1, 1), false},
		{d(2026, 0, 1), false}, {d(2026, 13, 1), false}, {d(2026, 1, 0), false}, {d(2026, 1, 32), false},
		{d(2026, 2, 29), false}, {d(2024, 2, 29), true}, {d(2026, 12, 21), true}, {d(2026, 12, -1), false},
		{shared.LocalDate{}, false},
	}
	for _, c := range cases {
		if got := c.date.Valid(); got != c.want {
			t.Errorf("%+v.Valid() = %v, want %v", c.date, got, c.want)
		}
	}
}

func TestLocalDateWeekdayAndAddDays(t *testing.T) {
	d := shared.LocalDate{Year: 2026, Month: time.December, Day: 21}
	if d.Weekday() != time.Monday {
		t.Errorf("Weekday = %v, want Monday", d.Weekday())
	}
	steps := []struct {
		n    int
		want string
	}{{0, "2026-12-21"}, {1, "2026-12-22"}, {10, "2026-12-31"}, {11, "2027-01-01"}, {-21, "2026-11-30"}, {365, "2027-12-21"}, {-1, "2026-12-20"}}
	for _, s := range steps {
		if got := d.AddDays(s.n).String(); got != s.want {
			t.Errorf("AddDays(%d) = %s, want %s", s.n, got, s.want)
		}
	}
	leap := shared.LocalDate{Year: 2024, Month: time.February, Day: 28}
	if leap.AddDays(1).String() != "2024-02-29" || leap.AddDays(2).String() != "2024-03-01" {
		t.Error("AddDays must cross a leap day")
	}
}

func TestLocalDateOrdering(t *testing.T) {
	a := shared.LocalDate{Year: 2026, Month: time.March, Day: 8}
	cases := []struct {
		other               shared.LocalDate
		before, after, same bool
		days                int
	}{
		{shared.LocalDate{Year: 2026, Month: time.March, Day: 8}, false, false, true, 0},
		{shared.LocalDate{Year: 2026, Month: time.March, Day: 9}, true, false, false, 1},
		{shared.LocalDate{Year: 2026, Month: time.March, Day: 7}, false, true, false, -1},
		{shared.LocalDate{Year: 2026, Month: time.April, Day: 1}, true, false, false, 24},
		{shared.LocalDate{Year: 2026, Month: time.February, Day: 28}, false, true, false, -8},
		{shared.LocalDate{Year: 2027, Month: time.January, Day: 1}, true, false, false, 299},
		{shared.LocalDate{Year: 2025, Month: time.December, Day: 31}, false, true, false, -67},
	}
	for _, c := range cases {
		if a.Before(c.other) != c.before || a.After(c.other) != c.after || a.Equal(c.other) != c.same || a.DaysUntil(c.other) != c.days {
			t.Errorf("%v vs %v: before=%v after=%v equal=%v days=%d", a, c.other, a.Before(c.other), a.After(c.other), a.Equal(c.other), a.DaysUntil(c.other))
		}
	}
}

func TestLocalDateDaysUntilAcrossLeapYear(t *testing.T) {
	a := shared.LocalDate{Year: 2024, Month: time.January, Day: 1}
	b := shared.LocalDate{Year: 2025, Month: time.January, Day: 1}
	if a.DaysUntil(b) != 366 || b.DaysUntil(a) != -366 {
		t.Errorf("DaysUntil across a leap year = %d / %d", a.DaysUntil(b), b.DaysUntil(a))
	}
}

func TestParseTimeOfDay(t *testing.T) {
	ok := []struct {
		in      string
		h, m, n int
	}{{"00:00", 0, 0, 0}, {"07:30", 7, 30, 450}, {"23:59", 23, 59, 1439}, {"12:00", 12, 0, 720}, {"09:05", 9, 5, 545}}
	for _, c := range ok {
		got, err := shared.ParseTimeOfDay(c.in)
		if err != nil || got.Hour != c.h || got.Minute != c.m || got.Minutes() != c.n || got.String() != c.in {
			t.Errorf("ParseTimeOfDay(%q) = %+v, %v", c.in, got, err)
		}
	}
	bad := []string{"", "7:30", "07:3", "07-30", "07:300", "24:00", "23:60", "99:99", "+7:30", "07:+5", "ab:cd", "0a:30", "07:3a", " 7:30", "07:30 ", "１２:00", "07:30\n"}
	for _, in := range bad {
		if _, err := shared.ParseTimeOfDay(in); !errors.Is(err, shared.ErrInvalidTimeOfDay) {
			t.Errorf("ParseTimeOfDay(%q) error = %v, want ErrInvalidTimeOfDay", in, err)
		}
	}
	if shared.ErrInvalidTimeOfDay.Error() != "time of day must be written HH:MM between 00:00 and 23:59" {
		t.Errorf("message = %q", shared.ErrInvalidTimeOfDay)
	}
}

func TestTimeOfDayValid(t *testing.T) {
	cases := []struct {
		t    shared.TimeOfDay
		want bool
	}{
		{shared.TimeOfDay{Hour: 0, Minute: 0}, true}, {shared.TimeOfDay{Hour: 23, Minute: 59}, true},
		{shared.TimeOfDay{Hour: 24, Minute: 0}, false}, {shared.TimeOfDay{Hour: -1, Minute: 0}, false},
		{shared.TimeOfDay{Hour: 0, Minute: 60}, false}, {shared.TimeOfDay{Hour: 0, Minute: -1}, false},
	}
	for _, c := range cases {
		if got := c.t.Valid(); got != c.want {
			t.Errorf("%+v.Valid() = %v, want %v", c.t, got, c.want)
		}
	}
}
