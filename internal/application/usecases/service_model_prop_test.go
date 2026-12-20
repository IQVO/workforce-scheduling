package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The model: a plain description of what the service must hold after each command. Three
// patterns in UTC, each shift eight hours long: S1 runs Monday to Friday from 08:00, NIGHT every
// day from 22:00, WKND on Saturday and Sunday from 10:00. A redefinition moves a pattern's start
// one hour earlier.
var (
	modelCodes   = []string{"S1", "NIGHT", "WKND"}
	modelBase    = shared.LocalDate{Year: 2026, Month: time.December, Day: 18}
	modelStartAt = map[string]int{"S1": 8, "NIGHT": 22, "WKND": 10}
)

type mPattern struct {
	retired bool
	variant int
	version int64
}

type mShift struct {
	code       string
	date       shared.LocalDate
	start, end time.Time
	cancelled  bool
	version    int64
}

type modelHarness struct {
	ctx      context.Context
	e        *env
	patterns map[string]*mPattern
	shifts   map[string]*mShift // by id
	order    []string           // ids in creation order
	frozen   map[string]views.ShiftView
	events   int
	seen     map[string]int
}

func newModelHarness(t *testing.T, seen map[string]int) *modelHarness {
	return &modelHarness{
		ctx: context.Background(), e: newEnv(t), patterns: map[string]*mPattern{}, shifts: map[string]*mShift{},
		frozen: map[string]views.ShiftView{}, seen: seen,
	}
}

func (h *modelHarness) hit(outcome string) { h.seen[outcome]++ }

func modelSpec(code string, variant int) usecases.PatternSpec {
	start := modelStartAt[code]
	if code == "NIGHT" {
		start -= variant
	} else {
		start += variant
	}
	days := map[string][]string{
		"S1":    {"Monday", "Tuesday", "Wednesday", "Thursday", "Friday"},
		"NIGHT": {"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"},
		"WKND":  {"Saturday", "Sunday"},
	}[code]
	return usecases.PatternSpec{
		Name: code, Zone: "UTC", Weekdays: days, Start: clockText(start), End: clockText((start + 8) % 24), CrossesMidnight: start+8 >= 24,
	}
}

func clockText(hour int) string {
	return time.Date(2000, 1, 1, hour, 0, 0, 0, time.UTC).Format("15:04")
}

func runsOn(code string, d shared.LocalDate) bool {
	switch code {
	case "S1":
		return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday
	case "WKND":
		return d.Weekday() == time.Saturday || d.Weekday() == time.Sunday
	default:
		return true
	}
}

func (h *modelHarness) occurrence(code string, d shared.LocalDate) (time.Time, time.Time) {
	start := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
	if code == "NIGHT" {
		start = start.Add(time.Duration(22-h.patterns[code].variant) * time.Hour)
	} else {
		start = start.Add(time.Duration(modelStartAt[code]+h.patterns[code].variant) * time.Hour)
	}
	return start, start.Add(8 * time.Hour)
}

// idAt returns the id of the shift with the natural key, "" when none.
func (h *modelHarness) idAt(code string, d shared.LocalDate) string {
	for _, id := range h.order {
		if s := h.shifts[id]; s.code == code && s.date.Equal(d) {
			return id
		}
	}
	return ""
}

func (h *modelHarness) drawDate(t *rapid.T) shared.LocalDate {
	return modelBase.AddDays(rapid.IntRange(0, 12).Draw(t, "day"))
}

func (h *modelHarness) drawCode(t *rapid.T) string {
	return rapid.SampledFrom(modelCodes).Draw(t, "code")
}

// drawId picks an existing shift most of the time and an id that was never minted otherwise.
func (h *modelHarness) drawId(t *rapid.T) string {
	if len(h.order) == 0 || rapid.IntRange(0, 9).Draw(t, "unknown") == 0 {
		return memory.SeqId(9999).String()
	}
	return rapid.SampledFrom(h.order).Draw(t, "id")
}

// expect checks a command's error against the model's: nil means success.
func (h *modelHarness) expect(t *rapid.T, what, outcome string, err, want error) bool {
	t.Helper()
	switch {
	case want == nil && err != nil:
		t.Fatalf("%s: %v, want success", what, err)
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
	h.hit(outcome)
	return want == nil
}

func (h *modelHarness) Tick(t *rapid.T) {
	h.e.clock.Advance(time.Duration(rapid.IntRange(0, 24).Draw(t, "halfHours")) * 30 * time.Minute)
}

func (h *modelHarness) Define(t *rapid.T) {
	code := h.drawCode(t)
	_, err := h.e.svc.DefinePattern(h.ctx, usecases.DefinePatternCmd{Site: "WH1", Code: code, PatternSpec: modelSpec(code, 0)})
	var want error
	if h.patterns[code] != nil {
		want = usecases.ErrPatternAlreadyDefined
	}
	if h.expect(t, "define "+code, "define:"+outcomeOf(want), err, want) {
		h.patterns[code] = &mPattern{version: 1}
	}
}

func (h *modelHarness) Redefine(t *rapid.T) {
	code, variant := h.drawCode(t), rapid.IntRange(0, 2).Draw(t, "variant")
	_, err := h.e.svc.RedefinePattern(h.ctx, usecases.RedefinePatternCmd{Site: "WH1", Code: code, PatternSpec: modelSpec(code, variant)})
	want := h.patternRefusal(code)
	if h.expect(t, "redefine "+code, "redefine:"+outcomeOf(want), err, want) {
		h.patterns[code].variant, h.patterns[code].version = variant, h.patterns[code].version+1
	}
}

func (h *modelHarness) Retire(t *rapid.T) {
	code := h.drawCode(t)
	_, err := h.e.svc.RetirePattern(h.ctx, "WH1", code)
	want := h.patternRefusal(code)
	if h.expect(t, "retire "+code, "retire:"+outcomeOf(want), err, want) {
		h.patterns[code].retired, h.patterns[code].version = true, h.patterns[code].version+1
	}
}

// patternRefusal is the refusal of a command on a pattern that must be defined and active.
func (h *modelHarness) patternRefusal(code string) error {
	switch p := h.patterns[code]; {
	case p == nil:
		return errNotFound
	case p.retired:
		return calendar.ErrPatternRetired
	}
	return nil
}

func outcomeOf(err error) string {
	if err == nil {
		return "ok"
	}
	return "refused"
}
