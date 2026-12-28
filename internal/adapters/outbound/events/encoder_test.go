package events_test

import (
	"context"
	"errors"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/events"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/flex"
	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
	"github.com/claudioed/workforce-scheduling/internal/domain/rules"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/timeoff"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// goldenIDs are the event ids of the golden envelopes: one per file, so the published examples
// (which equal the goldens) never show two different events with one id.
var goldenIDs = map[string]string{
	"shift_scheduled":   "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e01",
	"shift_rescheduled": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e02",
	"shift_cancelled":   "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e03",

	"qualification_granted": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e04", "qualification_granted_no_expiry": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e05",
	"qualification_renewed": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e06", "qualification_revoked": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e07",

	"work_rules_defined": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e08", "work_rules_changed": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e09",
	"work_rules_regular_shift":   "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e41",
	"coverage_evaluated_partial": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e42",
	"coverage_evaluated_covered": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e43",

	"schedule_published": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e0a", "associate_scheduled": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e0b",
	"associate_scheduled_late": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e0c", "associate_unscheduled": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e0d",

	"coverage_gap_opened": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e0e", "coverage_gap_closed": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e0f",

	"adherence_missed_late": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e11", "adherence_missed_no_show": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e12",

	"schedule_published_by_agent": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e10",

	"time_off_approved": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e21",

	"flex_offer_opened": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e31", "flex_offer_accepted": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e32", "flex_offer_filled": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e33", "flex_offer_gap_closed": "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5e34",
}

const fixedEventID = "9f7c2a1e-4b3d-4c5a-8e6f-1a2b3c4d5eff"

func fixedEncoder() events.Encoder { return encoderWithID(fixedEventID) }

func encoderWithID(id string) events.Encoder {
	return events.Encoder{NewID: func() string { return id }}
}

// golden compares got with testdata/<name>.golden.json (or rewrites it under -update).
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden.json")
	got = append(append([]byte{}, got...), '\n')
	if *update {
		check(t, os.WriteFile(path, got, 0o600))
	}
	want, err := os.ReadFile(path)
	check(t, err)
	if string(want) != string(got) {
		t.Fatalf("%s differs from its golden file\n got: %s\nwant: %s", name, got, want)
	}
}

func TestEnvelopeGoldenFiles(t *testing.T) {
	s := nightShift(t)
	scheduled := s.PullEvents()
	start := scheduled[0].(calendar.ShiftScheduled).Start
	later := raisedAt.Add(time.Hour)
	check(t, s.Reschedule(later, calendar.Window{Start: start.Add(time.Hour), End: start.Add(9 * time.Hour)}, nil))
	rescheduled := s.PullEvents()
	check(t, s.Cancel(later.Add(time.Hour), reasonCode(t)))
	cancelled := s.PullEvents()
	for name, ev := range map[string]calendar.Event{
		"shift_scheduled": scheduled[0], "shift_rescheduled": rescheduled[0], "shift_cancelled": cancelled[0],
	} {
		t.Run(name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[name]).Encode(context.Background(), ev)
			check(t, err)
			golden(t, name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != shiftID || m.EventID != goldenIDs[name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if got := m.Headers; len(got) != 1 || got[0].Key != "content-type" || got[0].Value != "application/cloudevents+json; charset=UTF-8" {
				t.Fatalf("headers = %+v, want only the content type", got)
			}
		})
	}
}

// The qualification events, encoded from a real profile, are the golden envelopes: the topic, the key
// and subject (the associate id), the attributes and the data of each, with the content type header.
func TestQualificationEnvelopeGoldenFiles(t *testing.T) {
	evs := qualificationEvents(t)
	for i, name := range []string{"qualification_granted", "qualification_granted_no_expiry", "qualification_renewed", "qualification_revoked"} {
		ev := evs[i]
		t.Run(name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[name]).Encode(context.Background(), ev)
			check(t, err)
			golden(t, name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != associateID || m.EventID != goldenIDs[name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if want := "com.warehouse.wms.workforce-scheduling.associate." + ev.EventName(); m.EventType != want {
				t.Fatalf("type = %q, want %q", m.EventType, want)
			}
			if got := m.Headers; len(got) != 1 || got[0].Key != "content-type" || got[0].Value != "application/cloudevents+json; charset=UTF-8" {
				t.Fatalf("headers = %+v, want only the content type", got)
			}
		})
	}
}

// The work rule events, encoded from a real policy, are the golden envelopes: the topic, the key and
// subject (the site), the attributes and the data of each, with the content type header.
func TestWorkRuleEnvelopeGoldenFiles(t *testing.T) {
	evs := ruleEvents(t)
	for i, name := range []string{"work_rules_defined", "work_rules_changed", "work_rules_regular_shift"} {
		ev := evs[i]
		t.Run(name, func(t *testing.T) {
			m, err := encoderWithID(goldenIDs[name]).Encode(context.Background(), ev)
			check(t, err)
			golden(t, name, m.Value)
			if m.Topic != "warehouse.workforce-scheduling.events" || string(m.Key) != ruleSite || m.EventID != goldenIDs[name] {
				t.Fatalf("topic %q key %q id %q", m.Topic, m.Key, m.EventID)
			}
			if want := "com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged"; m.EventType != want {
				t.Fatalf("type = %q, want %q", m.EventType, want)
			}
			if got := m.Headers; len(got) != 1 || got[0].Key != "content-type" || got[0].Value != "application/cloudevents+json; charset=UTF-8" {
				t.Fatalf("headers = %+v, want only the content type", got)
			}
		})
	}
}

func TestEventTypesAreTheCatalogueTypes(t *testing.T) {
	s := nightShift(t)
	evs := s.PullEvents()
	check(t, s.Cancel(raisedAt, reasonCode(t)))
	evs = append(evs, s.PullEvents()...)
	for _, ev := range qualificationEvents(t) {
		evs = append(evs, ev)
	}
	for _, ev := range ruleEvents(t) {
		evs = append(evs, ev)
	}
	for _, ev := range scheduleEvents(t)[:2] {
		evs = append(evs, ev)
	}
	want := []string{
		"com.warehouse.wms.workforce-scheduling.shift.ShiftScheduled",
		"com.warehouse.wms.workforce-scheduling.shift.ShiftCancelled",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationGranted",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationGranted",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationGranted",
		"com.warehouse.wms.workforce-scheduling.associate.QualificationRevoked",
		"com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged",
		"com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged",
		"com.warehouse.wms.workforce-scheduling.workrulepolicy.WorkRulePolicyChanged",
		"com.warehouse.wms.workforce-scheduling.schedule.SchedulePublished",
		"com.warehouse.wms.workforce-scheduling.schedule.AssociateScheduled",
	}
	msgs, err := events.Encoder{}.EncodeAll(context.Background(), evs...)
	check(t, err)
	var got []string
	for _, m := range msgs {
		got = append(got, m.EventType)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("types = %v, want %v", got, want)
	}
	if msgs[0].EventID == msgs[1].EventID || len(msgs[0].EventID) != 36 || msgs[0].EventID[14] != '4' {
		t.Fatalf("default ids %q %q: want two distinct version 4 UUIDs", msgs[0].EventID, msgs[1].EventID)
	}
}

type alienEvent struct{}

func (alienEvent) EventName() string { return "Alien" }

func TestAnEventWithoutAnEncoderIsRefused(t *testing.T) {
	_, err := events.Encoder{}.Encode(context.Background(), alienEvent{})
	if !errors.Is(err, events.ErrNoEncoder) {
		t.Fatalf("Encode(alien) = %v, want ErrNoEncoder", err)
	}
	s := nightShift(t)
	good := s.PullEvents()[0]
	out, err := events.Encoder{}.EncodeAll(context.Background(), good, alienEvent{}, good)
	if !errors.Is(err, events.ErrNoEncoder) || out != nil {
		t.Fatalf("EncodeAll = %v, %v: one event without an encoder must fail the whole call", out, err)
	}
}

func TestAnInvalidEventFailsLoudly(t *testing.T) {
	// A shifted subject is empty: the envelope refuses it and nothing is returned.
	for name, ev := range map[string]calendar.Event{
		"shift": calendar.ShiftScheduled{}, "grant": profile.QualificationGranted{}, "revoke": profile.QualificationRevoked{},
		"rules": rules.WorkRulePolicyChanged{}, "published": schedule.SchedulePublished{}, "scheduled": schedule.AssociateScheduled{},
		"unscheduled": schedule.AssociateUnscheduled{}, "coverage": coverage.CoverageGapDetected{}, "evaluated": coverage.CoverageEvaluated{}, "adherence": adherence.ScheduleAdherenceMissed{}, "timeoff": timeoff.TimeOffApproved{},
		"flex opened": flex.FlexOfferOpened{}, "flex accepted": flex.FlexOfferAccepted{}, "flex closed": flex.FlexOfferClosed{},
	} {
		if _, err := (events.Encoder{}).Encode(context.Background(), ev); err == nil || errors.Is(err, events.ErrNoEncoder) {
			t.Fatalf("Encode(empty %s event) = %v, want an encoding error", name, err)
		}
	}
}

// domainPackages are the domain packages whose events leave through the outbox: every directory under
// internal/domain, found on disk, so an event declared in a NEW aggregate package fails the sensors
// below until it has an encoder and a message in the contract (a list written here would be forgotten).
func domainPackages(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("..", "..", "..", "domain"))
	check(t, err)
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	// The directories are named, not counted: a lost directory fails, and so does a new one, whose events
	// then need an encoder (encoder.go), an AsyncAPI message and the count in TestEveryDomainEventHasAnEncoder.
	// The proposal package declares no event, it is a read-only computation (ADR 0020); neither does the kpi package, whose facts
	// are read from the events of the others (ADR 0021).
	if want := []string{"adherence", "calendar", "coverage", "flex", "kpi", "profile", "proposal", "rules", "schedule", "shared", "timeoff"}; !reflect.DeepEqual(out, want) {
		t.Fatalf("the domain packages read from disk are %v, want %v: a new aggregate package needs its events encoded and named here", out, want)
	}
	return out
}

// domainEventNames reads the domain packages and returns the types that declare EventName.
func domainEventNames(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, pkg := range domainPackages(t) {
		dir := filepath.Join("..", "..", "..", "domain", pkg)
		entries, err := os.ReadDir(dir)
		check(t, err)
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
			check(t, err)
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == "EventName" {
					names = append(names, receiverName(fn.Recv.List[0].Type))
				}
			}
		}
	}
	sort.Strings(names)
	return names
}

func receiverName(e ast.Expr) string {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	return e.(*ast.Ident).Name
}

// Every event the domain declares has an encoder, and every encoder is for a declared event.
func TestEveryDomainEventHasAnEncoder(t *testing.T) {
	declared := domainEventNames(t)
	// changed because: the evaluated coverage adds CoverageEvaluated
	if len(declared) != 15 {
		t.Fatalf("found %v, the test pins 15 events: a new event needs an encoder (encoder.go), an AsyncAPI message and this count", declared)
	}
	if got := events.EncodedEventNames(); !reflect.DeepEqual(got, declared) {
		t.Fatalf("encoders for %v, domain declares %v", got, declared)
	}
}

func TestTraceContextIsCapturedAtEncodingTime(t *testing.T) {
	prev := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })
	tid, _ := trace.TraceIDFromHex("0af7651916cd43dd8448eb211c80319c")
	sid, _ := trace.SpanIDFromHex("b7ad6b7169203331")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled, TraceState: mustState(t),
	}))
	m, err := fixedEncoder().Encode(ctx, nightShift(t).PullEvents()[0])
	check(t, err)
	got := map[string]string{}
	for _, h := range m.Headers {
		got[h.Key] = h.Value
	}
	if got["traceparent"] != "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01" || got["tracestate"] != "vendor=on" {
		t.Fatalf("headers = %v", got)
	}
	if len(m.Headers) != 3 {
		t.Fatalf("headers = %+v: want the content type, traceparent and tracestate", m.Headers)
	}
}

func mustState(t *testing.T) trace.TraceState {
	t.Helper()
	ts, err := trace.ParseTraceState("vendor=on")
	check(t, err)
	return ts
}

func TestKafkaHeadersKeepKeysAndValues(t *testing.T) {
	got := events.KafkaHeaders([]events.Header{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}})
	if len(got) != 2 || got[0].Key != "a" || string(got[0].Value) != "1" || got[1].Key != "b" || string(got[1].Value) != "2" {
		t.Fatalf("headers = %+v", got)
	}
}

// The fleet event standard: the entity segment of a type is lowercase with no separators. A hyphen there makes
// registries that parse the type skip the event.
func TestEntitySegmentsHaveNoSeparators(t *testing.T) {
	t.Parallel()
	contract, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "apis", "asyncapi.yaml"))
	if err != nil {
		t.Fatalf("read the contract: %v", err)
	}
	types := regexp.MustCompile(`com\.warehouse\.wms\.workforce-scheduling\.([^.\s]+)\.[A-Z]`).FindAllStringSubmatch(string(contract), -1)
	if len(types) == 0 {
		t.Fatal("no event type of this service in apis/asyncapi.yaml: the pattern no longer matches")
	}
	entity := regexp.MustCompile(`^[a-z0-9]+$`)
	for _, m := range types {
		if !entity.MatchString(m[1]) && !strings.HasPrefix(m[1], "<") {
			t.Errorf("entity segment %q in apis/asyncapi.yaml: want lowercase letters and digits only", m[1])
		}
	}
}
