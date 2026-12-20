package calendar_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestNewShiftPatternStartsActiveAtVersionOne(t *testing.T) {
	def := dayDef(t)
	def.Name = "  Day  shift "
	def.Weekdays = []time.Weekday{time.Friday, time.Monday, time.Friday, time.Wednesday}
	p := newPattern(t, "S1", def)
	if p.Site() != "WH1" || p.Code() != "S1" || p.Name() != "Day  shift" || p.Zone() != "Europe/Lisbon" {
		t.Errorf("identity fields: %v %v %q %q", p.Site(), p.Code(), p.Name(), p.Zone())
	}
	if !reflect.DeepEqual(p.Weekdays(), []time.Weekday{time.Monday, time.Wednesday, time.Friday}) {
		t.Errorf("Weekdays = %v, want sorted and unique", p.Weekdays())
	}
	if p.Start().String() != "06:00" || p.End().String() != "14:00" || p.CrossesMidnight() {
		t.Errorf("window = %v-%v crosses %v", p.Start(), p.End(), p.CrossesMidnight())
	}
	if p.Status() != calendar.PatternActive || p.Version() != 1 {
		t.Errorf("status %v version %d", p.Status(), p.Version())
	}
	if !reflect.DeepEqual(p.Breaks(), def.Breaks) {
		t.Errorf("Breaks = %v", p.Breaks())
	}
}

func TestShiftPatternKeepsItsOwnCopies(t *testing.T) {
	def := dayDef(t)
	p := newPattern(t, "S1", def)
	def.Breaks[0].Minutes = 99
	def.Weekdays[0] = time.Sunday
	p.Breaks()[0].Minutes = 77
	p.Weekdays()[0] = time.Saturday
	if p.Breaks()[0].Minutes != 30 || p.Weekdays()[0] != time.Monday {
		t.Errorf("the pattern shares memory with a caller: %v %v", p.Breaks(), p.Weekdays())
	}
}

func TestNewShiftPatternRefusesIdentity(t *testing.T) {
	if _, err := calendar.NewShiftPattern("", mustCode(t, "S1"), dayDef(t)); !errors.Is(err, shared.ErrInvalidSiteCode) {
		t.Errorf("blank site error = %v", err)
	}
	if _, err := calendar.NewShiftPattern(" WH1", mustCode(t, "S1"), dayDef(t)); !errors.Is(err, shared.ErrInvalidSiteCode) {
		t.Errorf("untrimmed site error = %v", err)
	}
	if _, err := calendar.NewShiftPattern(mustSite(t), "", dayDef(t)); !errors.Is(err, shared.ErrInvalidShiftCode) {
		t.Errorf("blank code error = %v", err)
	}
}

func TestNewShiftPatternRefusesNames(t *testing.T) {
	for _, name := range []string{"", "   ", "\t", strings.Repeat("a", 61), "a\x00b", "a\nb", "a\tb", "a\u007fb"} {
		def := dayDef(t)
		def.Name = name
		if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidName) {
			t.Errorf("name %q error = %v, want ErrInvalidName", name, err)
		}
	}
	for _, name := range []string{"a", strings.Repeat("a", 60), strings.Repeat("é", 60), "Turno da manhã"} {
		def := dayDef(t)
		def.Name = name
		if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); err != nil {
			t.Errorf("name %q error = %v, want accepted", name, err)
		}
	}
	if calendar.ErrInvalidName.Error() != "pattern name must be 1..60 characters without control characters" {
		t.Errorf("message = %q", calendar.ErrInvalidName)
	}
}

// Zone names must be canonical IANA names, whatever the host's file system accepts: a name that
// loads on a case-insensitive file system but not on Linux would fail every restore there.
func TestNewShiftPatternRefusesZones(t *testing.T) {
	refused := []string{
		"", "Local", "Mars/Olympus", "lisbon", "../etc/passwd", " Europe/Lisbon", "Europe/Lisbon ",
		"europe/lisbon", "EUROPE/LISBON", "Europe/LISBON", "Europe/lisbon", "America/ARGENTINA/Buenos_Aires",
		"Factory", "posixrules", "posix/Europe/Lisbon", "right/Europe/Lisbon",
		"EST", "EST5EDT", "GMT", "Zulu", "UCT", "Etc", "Europe/", "/Europe/Lisbon", "Europe//Lisbon", "Europe/Lis bon",
		"Europe/Lisbon/", "Europe/Lis\x00bon", "Europe/Lisbon\n", "Europe/Lisb\u00f3n", "utc", "Utc",
	}
	for _, zone := range refused {
		def := dayDef(t)
		def.Zone = zone
		if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidZone) {
			t.Errorf("zone %q error = %v, want ErrInvalidZone", zone, err)
		}
		if err := newPattern(t, "S1", dayDef(t)).Redefine(def); !errors.Is(err, calendar.ErrInvalidZone) {
			t.Errorf("Redefine with zone %q error = %v, want ErrInvalidZone", zone, err)
		}
	}
	accepted := []string{
		"UTC", "Etc/UTC", "Etc/GMT+12", "Etc/GMT-14", "America/New_York", "Asia/Kolkata", "America/Sao_Paulo",
		"Australia/Lord_Howe", "Pacific/Apia", "Pacific/Auckland", "America/Argentina/Buenos_Aires",
		"America/Port-au-Prince", "America/Indiana/Knox", "America/North_Dakota/New_Salem", "Antarctica/DumontDUrville",
	}
	for _, zone := range accepted {
		def := dayDef(t)
		def.Zone = zone
		if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); err != nil {
			t.Errorf("zone %q error = %v, want accepted", zone, err)
		}
	}
}

func TestNewShiftPatternRefusesWeekdays(t *testing.T) {
	for _, days := range [][]time.Weekday{nil, {}, {7}, {-1}, {time.Monday, 8}, {time.Weekday(-3), time.Monday}} {
		def := dayDef(t)
		def.Weekdays = days
		if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidWeekdays) {
			t.Errorf("weekdays %v error = %v, want ErrInvalidWeekdays", days, err)
		}
	}
	def := dayDef(t)
	def.Weekdays = []time.Weekday{time.Sunday}
	if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); err != nil {
		t.Errorf("only Sunday: %v", err)
	}
	def.Weekdays = []time.Weekday{time.Saturday}
	if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); err != nil {
		t.Errorf("only Saturday: %v", err)
	}
}

// window builds a definition from clock times and the overnight flag.
func window(t *testing.T, start, end string, crosses bool) calendar.PatternDefinition {
	def := dayDef(t)
	def.Breaks = nil
	def.Start, def.End, def.CrossesMidnight = tod(t, start), tod(t, end), crosses
	return def
}

func TestNewShiftPatternWindowBoundaries(t *testing.T) {
	cases := []struct {
		name       string
		start, end string
		crosses    bool
		ok         bool
	}{
		{"29 minutes", "06:00", "06:29", false, false},
		{"30 minutes", "06:00", "06:30", false, true},
		{"960 minutes", "06:00", "22:00", false, true},
		{"961 minutes", "06:00", "22:01", false, false},
		{"29 minutes overnight", "23:45", "00:14", true, false},
		{"30 minutes overnight", "23:45", "00:15", true, true},
		{"960 minutes overnight", "14:00", "06:00", true, true},
		{"961 minutes overnight", "14:00", "06:01", true, false},
		{"start equals end", "06:00", "06:00", false, false},
		{"start equals end flagged", "06:00", "06:00", true, false},
		{"end before start without the flag", "22:00", "06:00", false, false},
		{"end after start with the flag", "06:00", "14:00", true, false},
		{"midnight end needs the flag", "22:00", "00:00", true, true},
		{"midnight end without the flag", "22:00", "00:00", false, false},
		{"midnight start", "00:00", "08:00", false, true},
	}
	for _, c := range cases {
		_, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), window(t, c.start, c.end, c.crosses))
		if c.ok && err != nil || !c.ok && !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("%s: error = %v, want ok=%v", c.name, err, c.ok)
		}
	}
	def := window(t, "06:00", "14:00", false)
	def.Start = shared.TimeOfDay{Hour: 24}
	if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("invalid start error = %v", err)
	}
	def = window(t, "06:00", "14:00", false)
	def.End = shared.TimeOfDay{Minute: 60}
	if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidWindow) {
		t.Errorf("invalid end error = %v", err)
	}
	want := "shift window must end after it starts, agree with the overnight flag and last 30 minutes to 16 hours"
	if calendar.ErrInvalidWindow.Error() != want {
		t.Errorf("message = %q", calendar.ErrInvalidWindow)
	}
}

func TestNewShiftPatternChecksBreaksAgainstTheNominalLength(t *testing.T) {
	def := window(t, "06:00", "06:30", false)
	def.Breaks = []calendar.PlannedBreak{{OffsetMinutes: 25, Minutes: 5}}
	if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); err != nil {
		t.Errorf("break ending at the end: %v", err)
	}
	def.Breaks = []calendar.PlannedBreak{{OffsetMinutes: 26, Minutes: 5}}
	if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidBreaks) {
		t.Errorf("break past the end error = %v", err)
	}
}

func TestRedefineReplacesEveryDefinableField(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	if err := p.Redefine(nightDef(t)); err != nil {
		t.Fatal(err)
	}
	if p.Site() != "WH1" || p.Code() != "S1" || p.Name() != "Night" || !p.CrossesMidnight() || p.Version() != 2 || len(p.Breaks()) != 0 {
		t.Errorf("after Redefine: %v %v %q crosses %v v%d breaks %v", p.Site(), p.Code(), p.Name(), p.CrossesMidnight(), p.Version(), p.Breaks())
	}
	if len(p.Weekdays()) != 7 || p.Start().String() != "22:00" || p.End().String() != "06:00" {
		t.Errorf("after Redefine: %v %v %v", p.Weekdays(), p.Start(), p.End())
	}
	same := p.Snapshot()
	if err := p.Redefine(nightDef(t)); err != nil || p.Version() != 3 || !reflect.DeepEqual(p.Snapshot().Name, same.Name) {
		t.Errorf("a redefinition with the same fields still bumps the version: %v v%d", err, p.Version())
	}
}

func TestRedefineRefusesAnInvalidDefinitionAndChangesNothing(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	before := p.Snapshot()
	bad := dayDef(t)
	bad.Zone = "Local"
	if err := p.Redefine(bad); !errors.Is(err, calendar.ErrInvalidZone) {
		t.Errorf("error = %v", err)
	}
	if !reflect.DeepEqual(before, p.Snapshot()) {
		t.Error("a refused Redefine changed the pattern")
	}
}

func TestRetire(t *testing.T) {
	p := newPattern(t, "S1", dayDef(t))
	if err := p.Retire(); err != nil || p.Status() != calendar.PatternRetired || p.Version() != 2 {
		t.Fatalf("Retire: %v status %v v%d", err, p.Status(), p.Version())
	}
	if err := p.Retire(); !errors.Is(err, calendar.ErrPatternRetired) || p.Version() != 2 {
		t.Errorf("second Retire: %v v%d", err, p.Version())
	}
	before := p.Snapshot()
	if err := p.Redefine(nightDef(t)); !errors.Is(err, calendar.ErrPatternRetired) || !reflect.DeepEqual(before, p.Snapshot()) {
		t.Errorf("Redefine of a retired pattern: %v", err)
	}
	if _, err := p.Occurrence(day(t, "2026-12-21")); !errors.Is(err, calendar.ErrPatternRetired) {
		t.Errorf("Occurrence of a retired pattern: %v", err)
	}
	if p.Name() != "Day" {
		t.Error("a retired pattern stays readable")
	}
	if calendar.ErrPatternRetired.Error() != "shift pattern is retired" {
		t.Errorf("message = %q", calendar.ErrPatternRetired)
	}
}

// A clock time outside 00:00..23:59 is refused by itself. The values below give a nominal length inside
// 30 minutes..16 hours, so only the clock time check can refuse them.
func TestNewShiftPatternRefusesAClockTimeOutsideTheDay(t *testing.T) {
	for _, c := range []struct {
		name       string
		start, end shared.TimeOfDay
	}{
		{"minute 60", shared.TimeOfDay{Hour: 0, Minute: 60}, shared.TimeOfDay{Hour: 8, Minute: 0}},
		{"negative hour", shared.TimeOfDay{Hour: -1, Minute: 0}, shared.TimeOfDay{Hour: 6, Minute: 0}},
		{"hour 24", shared.TimeOfDay{Hour: 20, Minute: 0}, shared.TimeOfDay{Hour: 24, Minute: 0}},
		{"negative minute", shared.TimeOfDay{Hour: 8, Minute: -1}, shared.TimeOfDay{Hour: 16, Minute: 0}},
	} {
		def := dayDef(t)
		def.Start, def.End, def.Breaks = c.start, c.end, nil
		if _, err := calendar.NewShiftPattern(mustSite(t), mustCode(t, "S1"), def); !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("%s: NewShiftPattern error = %v", c.name, err)
		}
		p := newPattern(t, "S1", dayDef(t))
		if err := p.Redefine(def); !errors.Is(err, calendar.ErrInvalidWindow) {
			t.Errorf("%s: Redefine error = %v", c.name, err)
		}
	}
}
