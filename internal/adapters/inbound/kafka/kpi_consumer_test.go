package kafka

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	segmentio "github.com/segmentio/kafka-go"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const (
	goldenShift = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")
	otherShift  = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ac")
)

func kpiFilter() repository.KPIFilter {
	w, err := kpi.NewWindow(shared.LocalDate{Year: 2026, Month: 12, Day: 1}, shared.LocalDate{Year: 2027, Month: 1, Day: 31})
	if err != nil {
		panic(err)
	}
	return repository.KPIFilter{Site: "WH1", Window: w, Limit: 1000, AsOf: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// Every message this service's own encoders are tested to emit that the projection folds is read into the fact it says.
func TestEveryGoldenMessageOfThisServiceIsReadIntoItsFact(t *testing.T) {
	d := shared.LocalDate{Year: 2026, Month: 12, Day: 21}
	for name, want := range map[string]kpi.Fact{
		"shift_scheduled": kpi.ShiftFact{Shift: goldenShift, Site: "WH1", Date: d, Code: "NIGHT", Version: 1},
		"shift_cancelled": kpi.ShiftFact{Shift: goldenShift, Site: "WH1", Date: d, Code: "NIGHT", Cancelled: true, Version: 3},
		"associate_scheduled_late": kpi.AssignmentFact{Site: "WH1", Shift: "0194f3c2-7b1a-7c3e-8a5d-1234567890ad", Associate: "EMP-2001", Present: true, Late: true,
			Start: at("2026-12-23T11:00:00Z"), End: at("2026-12-23T19:00:00Z"), Version: 5},
		"associate_unscheduled":      kpi.AssignmentFact{Site: "WH1", Shift: otherShift, Associate: "EMP-2001", Present: false, Start: at("2027-01-13T11:00:00Z"), End: at("2027-01-13T11:00:00Z").Add(8 * time.Hour), Version: 6},
		"coverage_gap_opened":        kpi.GapFact{Site: "WH1", Shift: goldenShift, Path: "PICK", Gap: 3, Version: 2},
		"coverage_gap_closed":        kpi.GapFact{Site: "WH1", Shift: goldenShift, Path: "PICK", Gap: 0, Version: 3},
		"coverage_evaluated_partial": kpi.CoverageFact{Site: "WH1", Shift: goldenShift, Path: "PICK", Required: 15, Published: 12, Version: 2},
		"coverage_evaluated_covered": kpi.CoverageFact{Site: "WH1", Shift: goldenShift, Path: "PICK", Required: 15, Published: 15, Version: 3},
		"work_rules_defined":         kpi.WorkRuleFact{Site: "WH1", Version: 1},
		"work_rules_changed":         kpi.WorkRuleFact{Site: "WH1", Version: 2},
		"work_rules_regular_shift":   kpi.WorkRuleFact{Site: "WH1", Regular: 420, Version: 3},
		"adherence_missed_late":      kpi.MissFact{Site: "WH1", Shift: goldenShift, Associate: "A-1001", Outcome: kpi.OutcomeLate, Version: 3},
		"adherence_missed_no_show":   kpi.MissFact{Site: "WH1", Shift: goldenShift, Associate: "A-1001", Outcome: kpi.OutcomeNoShow, Version: 2},
		"flex_offer_opened":          kpi.OfferFact{Site: "WH1", Offer: "0194f3c2-7b1a-7c3e-8a5f-1234567890ab", Shift: goldenShift, Path: "PICK", Kind: kpi.KindVET, Offered: 2, Version: 1},
		"flex_offer_accepted": kpi.OfferFact{Site: "WH1", Offer: "0194f3c2-7b1a-7c3e-8a5f-1234567890ab", Shift: goldenShift, Path: "PICK", Kind: kpi.KindVET,
			Offered: 2, Accepted: 1, Version: 2},
		"flex_offer_filled": kpi.OfferFact{Site: "WH1", Offer: "0194f3c2-7b1a-7c3e-8a5f-1234567890ab", Shift: goldenShift, Path: "PICK", Kind: kpi.KindVET,
			Offered: 2, Accepted: 2, Closed: true, Reason: "FILLED", Version: 4},
		"flex_offer_gap_closed": kpi.OfferFact{Site: "WH1", Offer: "0194f3c2-7b1a-7c3e-8a5f-1234567890ab", Shift: goldenShift, Path: "PICK", Kind: kpi.KindVET,
			Offered: 2, Accepted: 1, Closed: true, Reason: "GAP_CLOSED", Version: 3},
	} {
		m, err := decodeKPI(golden(t, name))
		if err != nil || m == nil {
			t.Errorf("%s: decode = %v, %v", name, m, err)
			continue
		}
		if !reflect.DeepEqual(m.fact, want) {
			t.Errorf("%s: fact = %+v, want %+v", name, m.fact, want)
		}
		if err := m.fact.Validate(); err != nil {
			t.Errorf("%s: the producer's own message is refused by the fact's rule: %v", name, err)
		}
		if m.event.ID == "" || m.event.Time.IsZero() || !strings.HasPrefix(m.event.Type, "com.warehouse.wms.workforce-scheduling.") {
			t.Errorf("%s: event = %+v", name, m.event)
		}
	}
}

// What the service publishes that no figure is folded from is acknowledged and forgotten: no claim, nothing stored, no dead
// letter, and a future type of this service is ignored the same way until a projection exists for it.
func TestATypeNoFigureIsFoldedFromIsCommittedPastAndForgotten(t *testing.T) {
	h := newKPIHarness(t)
	future := edited(t, golden(t, "shift_scheduled"), func(m map[string]any) {
		m["type"] = "com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled.v2"
		m["dataschema"] = "urn:warehouse:workforce-scheduling:events:ShiftScheduled:v2"
	}, nil)
	h.mustRun(t, golden(t, "schedule_published"), golden(t, "qualification_granted"), golden(t, "qualification_revoked"), golden(t, "time_off_approved"), future)
	if h.committed() != 5 || len(h.dlq.written) != 0 || h.store.Statements != 0 || h.observer.count(usecases.OutcomeUnknown) != 5 {
		t.Fatalf("committed %d, dead letters %d, store statements %d, unknown %d; want 5, 0, 0, 5", h.committed(), len(h.dlq.written), h.store.Statements, h.observer.count(usecases.OutcomeUnknown))
	}
}

func TestADuplicateIsAppliedOnceAndCountedAsOne(t *testing.T) {
	h := newKPIHarness(t)
	h.mustRun(t, golden(t, "shift_scheduled"), golden(t, "coverage_evaluated_partial"), golden(t, "coverage_evaluated_partial"), golden(t, "coverage_evaluated_partial"))
	if h.observer.count(usecases.OutcomeApplied) != 2 || h.observer.count(usecases.OutcomeDuplicate) != 2 || h.committed() != 4 {
		t.Fatalf("outcomes = %v, committed %d; want 2 applied, 2 duplicate, 4 committed", h.observer.outcomes, h.committed())
	}
	rows, _ := h.store.Coverage(context.Background(), kpiFilter())
	if len(rows) != 1 || rows[0].Required != 15 || rows[0].Published != 12 {
		t.Fatalf("coverage = %+v", rows)
	}
}

// Whatever order the messages arrive in, the highest version of each key stands: a cancellation before the scheduling, a
// close before the acceptances, a gap that closes before the one that opened it.
func TestTheHighestVersionStandsWhateverTheOrderOfArrival(t *testing.T) {
	inOrder := [][]byte{
		golden(t, "shift_scheduled"), golden(t, "coverage_evaluated_partial"), golden(t, "coverage_evaluated_covered"),
		golden(t, "flex_offer_opened"), golden(t, "flex_offer_accepted"), golden(t, "flex_offer_filled"),
	}
	h := newKPIHarness(t)
	h.mustRun(t, inOrder...)
	want := h.report(t)
	for _, order := range [][]int{{5, 4, 3, 2, 1, 0}, {2, 1, 0, 5, 4, 3}, {1, 0, 2, 5, 3, 4}, {3, 5, 0, 2, 4, 1}} {
		g := newKPIHarness(t)
		var msgs [][]byte
		for _, i := range order {
			msgs = append(msgs, inOrder[i])
		}
		g.mustRun(t, msgs...)
		if got := g.report(t); got != want {
			t.Errorf("order %v ends at\n%s\nwant\n%s", order, got, want)
		}
	}
	if !strings.Contains(want, "required=15 published=15") || !strings.Contains(want, "filled=1") {
		t.Fatalf("the report does not hold the final state of the stream:\n%s", want)
	}
}

// report is every report of the harness's store for the golden shift's window, as text.
func (h *kpiHarness) report(t *testing.T) string {
	t.Helper()
	ctx, f := context.Background(), kpiFilter()
	cov, err1 := h.store.Coverage(ctx, f)
	flex, err2 := h.store.Flex(ctx, f)
	sum, err3 := h.store.Summary(ctx, f)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range cov {
		fmt.Fprintf(&b, "coverage %s %s required=%d published=%d counted=%d\n", r.Date, r.Path, r.Required, r.Published, r.Counted)
	}
	for _, r := range flex {
		fmt.Fprintf(&b, "flex %s opened=%d filled=%d\n", r.Date, r.VetOpened, r.VetFilled)
	}
	fmt.Fprintf(&b, "summary %+v", sum)
	return b.String()
}

// Replaying the whole stream into the same store, as a rebuild or a rewound group does, changes nothing.
func TestReplayingTheStreamChangesNothing(t *testing.T) {
	stream := [][]byte{
		golden(t, "shift_scheduled"), golden(t, "associate_scheduled_late"), golden(t, "coverage_evaluated_partial"), golden(t, "adherence_missed_no_show"),
		golden(t, "flex_offer_opened"), golden(t, "flex_offer_filled"), golden(t, "shift_cancelled"),
	}
	h := newKPIHarness(t)
	h.mustRun(t, stream...)
	before := h.report(t)
	h.mustRun(t, stream...)
	if got := h.report(t); got != before {
		t.Fatalf("a replay changed the reports:\n%s\nwas\n%s", got, before)
	}
	if h.observer.count(usecases.OutcomeDuplicate) != len(stream) {
		t.Errorf("the replay was not read as duplicates: %v", h.observer.outcomes)
	}
}

func TestAMalformedMessageIsDeadLetteredWithItsCauseAndTheLoopGoesOn(t *testing.T) {
	good := golden(t, "shift_scheduled")
	for name, bad := range map[string][]byte{
		"not json":                  []byte("{not json"),
		"the retired flat envelope": []byte(`{"event_id":"1","event_type":"ShiftScheduled","occurred_at":"2026-12-21T00:00:00Z","data":{}}`),
		"a field missing":           edited(t, good, nil, func(d map[string]any) { delete(d, "shift_date") }),
		"a field null":              edited(t, good, nil, func(d map[string]any) { d["site"] = nil }),
		"a field of the wrong type": edited(t, good, nil, func(d map[string]any) { d["version"] = "one" }),
		"a dataschema of another version": edited(t, good, func(m map[string]any) {
			m["dataschema"] = "urn:warehouse:workforce-scheduling:events:ShiftScheduled:v2"
		}, nil),
		"a date that is no day":                      edited(t, good, nil, func(d map[string]any) { d["shift_date"] = "2026-13-45" }),
		"a site with a control character":            edited(t, good, nil, func(d map[string]any) { d["site"] = "WH\x001" }),
		"a version of zero":                          edited(t, good, nil, func(d map[string]any) { d["version"] = 0 }),
		"an assignment with no start":                edited(t, golden(t, "associate_scheduled_late"), nil, func(d map[string]any) { d["shift_start"] = "soon" }),
		"a miss of another outcome":                  edited(t, golden(t, "adherence_missed_late"), nil, func(d map[string]any) { d["outcome"] = "early_leave" }),
		"an offer taking more heads than it offered": edited(t, golden(t, "flex_offer_accepted"), nil, func(d map[string]any) { d["heads_accepted"] = 9 }),
		"a closed offer with no reason":              edited(t, golden(t, "flex_offer_filled"), nil, func(d map[string]any) { d["reason"] = "" }),
	} {
		h := newKPIHarness(t)
		h.mustRun(t, bad, golden(t, "shift_cancelled"))
		if len(h.dlq.written) != 1 || h.observer.count(usecases.OutcomePoison) != 1 || h.committed() != 2 {
			t.Errorf("%s: dead letters %d, poison %d, committed %d; want 1, 1, 2", name, len(h.dlq.written), h.observer.count(usecases.OutcomePoison), h.committed())
			continue
		}
		dead := h.dlq.written[0]
		if string(dead.Value) != string(bad) || !hasHeader(dead, "x-dlq-error") || !hasHeader(dead, "x-dlq-failed-at") {
			t.Errorf("%s: the dead letter lost the raw message or its cause: %+v", name, dead.Headers)
		}
		if h.observer.count(usecases.OutcomeApplied) != 1 {
			t.Errorf("%s: the message after the poison one was not applied", name)
		}
	}
}

func hasHeader(m segmentio.Message, key string) bool {
	for _, h := range m.Headers {
		if h.Key == key && len(h.Value) > 0 {
			return true
		}
	}
	return false
}

// A failure of the environment is retried until it passes and is never dead-lettered, and the offset is committed only after.
func TestAFailureOfTheEnvironmentIsRetriedAndNeverDeadLettered(t *testing.T) {
	h := newKPIHarness(t)
	stub := &stubApplier{errs: []error{errDatabaseDown, errDatabaseDown, errors.New("deadline exceeded")}, next: &usecases.ProjectKPI{Store: h.store}}
	h.build(stub)
	h.mustRun(t, golden(t, "shift_scheduled"))
	if stub.calls != 4 || h.observer.count(usecases.OutcomeRetried) != 3 || h.observer.count(usecases.OutcomeApplied) != 1 || len(h.dlq.written) != 0 || h.committed() != 1 {
		t.Fatalf("calls %d, retried %d, applied %d, dead letters %d, committed %d; want 4, 3, 1, 0, 1",
			stub.calls, h.observer.count(usecases.OutcomeRetried), h.observer.count(usecases.OutcomeApplied), len(h.dlq.written), h.committed())
	}
}

// A refusal of the data by the store is dead-lettered at once, without a retry.
func TestAWriteTheStoreRefusesForItsDataIsDeadLetteredWithoutARetry(t *testing.T) {
	h := newKPIHarness(t)
	stub := &stubApplier{errs: []error{fmt.Errorf("%w: value out of range", ports.ErrStoreRejected)}, next: &usecases.ProjectKPI{Store: h.store}}
	h.build(stub)
	h.mustRun(t, golden(t, "shift_scheduled"))
	if stub.calls != 1 || len(h.dlq.written) != 1 || h.committed() != 1 {
		t.Fatalf("calls %d, dead letters %d, committed %d; want 1, 1, 1", stub.calls, len(h.dlq.written), h.committed())
	}
}

// A shutdown that cuts a retry short leaves the message uncommitted and unparked: it is read again on the next start.
func TestAShutdownDuringARetryLeavesTheMessageForTheNextStart(t *testing.T) {
	h := newKPIHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	stub := &kpiCancellingApplier{cancel: cancel}
	h.build(stub)
	h.reader.steps, h.reader.cancel = []fetchStep{{msg: kpiMsg(golden(t, "shift_scheduled"))}}, cancel
	if err := h.consumer.Run(ctx); err != nil {
		t.Fatalf("Run = %v, want a clean stop", err)
	}
	if h.committed() != 0 || len(h.dlq.written) != 0 {
		t.Fatalf("committed %d, dead letters %d: a message only the shutdown interrupted must be neither", h.committed(), len(h.dlq.written))
	}
}

type kpiCancellingApplier struct{ cancel context.CancelFunc }

func (c *kpiCancellingApplier) Execute(context.Context, repository.KPIEvent, kpi.Fact) (string, error) {
	c.cancel()
	return "", errDatabaseDown
}

func TestADeadLetterThatCannotBeWrittenEndsTheLoopWithoutCommitting(t *testing.T) {
	h := newKPIHarness(t)
	h.dlq.err = errors.New("broker unavailable")
	err := h.run(fetchStep{msg: kpiMsg([]byte("{not json"))})
	if err == nil || h.committed() != 0 {
		t.Fatalf("Run = %v, committed %d; want an error and nothing committed", err, h.committed())
	}
}
