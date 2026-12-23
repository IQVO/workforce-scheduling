package shared

import (
	"errors"
	"fmt"
	"time"
)

const (
	// MinYear and MaxYear bound a LocalDate.
	MinYear = 2000
	MaxYear = 2100

	minutesPerHour = 60
	hoursPerDay    = 24
)

var (
	// ErrInvalidLocalDate is returned for text that is not a real YYYY-MM-DD day in 2000..2100.
	ErrInvalidLocalDate = errors.New("local date must be a real calendar day written YYYY-MM-DD, year 2000..2100")
	// ErrInvalidTimeOfDay is returned for text that is not HH:MM between 00:00 and 23:59.
	ErrInvalidTimeOfDay = errors.New("time of day must be written HH:MM between 00:00 and 23:59")
)

// LocalDate is a calendar day with no time zone inside.
type LocalDate struct {
	Year  int
	Month time.Month
	Day   int
}

// ParseLocalDate reads a strict YYYY-MM-DD day.
func ParseLocalDate(s string) (LocalDate, error) {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return LocalDate{}, ErrInvalidLocalDate
	}
	y, okY := digits(s[0:4])
	m, okM := digits(s[5:7])
	d, okD := digits(s[8:10])
	date := LocalDate{Year: y, Month: time.Month(m), Day: d}
	if !okY || !okM || !okD || !date.Valid() {
		return LocalDate{}, ErrInvalidLocalDate
	}
	return date, nil
}

// digits reads s as a non-negative decimal number and reports whether every byte is a digit.
func digits(s string) (int, bool) {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
	}
	return n, true
}

// Valid reports whether the date is a real calendar day with a year in 2000..2100.
func (d LocalDate) Valid() bool {
	if d.Year < MinYear || d.Year > MaxYear {
		return false
	}
	t := d.utc()
	return t.Year() == d.Year && t.Month() == d.Month && t.Day() == d.Day
}

func (d LocalDate) utc() time.Time {
	return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
}

// IsZero reports whether the date is the zero value, which this context uses for "no date".
func (d LocalDate) IsZero() bool { return d == LocalDate{} }

func (d LocalDate) key() int { return d.Year*10000 + int(d.Month)*100 + d.Day }

// String returns YYYY-MM-DD.
func (d LocalDate) String() string {
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day)
}

// Weekday returns the day of the week.
func (d LocalDate) Weekday() time.Weekday { return d.utc().Weekday() }

// AddDays returns the date n days later (earlier for a negative n).
func (d LocalDate) AddDays(n int) LocalDate {
	t := d.utc().AddDate(0, 0, n)
	return LocalDate{Year: t.Year(), Month: t.Month(), Day: t.Day()}
}

// Before reports whether d is an earlier day than o.
func (d LocalDate) Before(o LocalDate) bool { return d.key() < o.key() }

// After reports whether d is a later day than o.
func (d LocalDate) After(o LocalDate) bool { return d.key() > o.key() }

// Equal reports whether both are the same day.
func (d LocalDate) Equal(o LocalDate) bool { return d.key() == o.key() }

// DaysUntil returns the number of days from d to o (negative when o is earlier).
func (d LocalDate) DaysUntil(o LocalDate) int {
	return int(o.utc().Sub(d.utc()) / (hoursPerDay * time.Hour))
}

// TimeOfDay is a wall-clock time with no date and no time zone.
type TimeOfDay struct {
	Hour   int
	Minute int
}

// ParseTimeOfDay reads a strict HH:MM time.
func ParseTimeOfDay(s string) (TimeOfDay, error) {
	if len(s) != 5 || s[2] != ':' {
		return TimeOfDay{}, ErrInvalidTimeOfDay
	}
	h, okH := digits(s[0:2])
	m, okM := digits(s[3:5])
	t := TimeOfDay{Hour: h, Minute: m}
	if !okH || !okM || !t.Valid() {
		return TimeOfDay{}, ErrInvalidTimeOfDay
	}
	return t, nil
}

// Valid reports whether the time is between 00:00 and 23:59.
func (t TimeOfDay) Valid() bool {
	return t.Hour >= 0 && t.Hour < hoursPerDay && t.Minute >= 0 && t.Minute < minutesPerHour
}

// String returns HH:MM.
func (t TimeOfDay) String() string { return fmt.Sprintf("%02d:%02d", t.Hour, t.Minute) }

// Minutes returns the minutes since midnight.
func (t TimeOfDay) Minutes() int { return t.Hour*minutesPerHour + t.Minute }

// Version is the optimistic-concurrency counter of an aggregate.
type Version int64

// Next returns the following version.
func (v Version) Next() Version { return v + 1 }
