package kafka

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The messages the analytics projector reads: this service's OWN events, on its own integration topic (ADR 0021). The
// contract is the one this repo publishes (apis/asyncapi.yaml and the golden messages of the encoders): the full `type` and the
// v1 dataschema of each, never a short name. Every other type of the topic is ignored (committed past, nothing stored), a new
// type of this service included until a projection is written for it.
const (
	// KPITopic is the topic the projector reads, the integration topic of this service.
	KPITopic = "warehouse.workforce-scheduling.events"
	// KPIDLQTopicSuffix names the dead-letter topic relative to the consumed topic (<topic>.dlq).
	KPIDLQTopicSuffix = ".dlq"

	entityShift     = "shift"
	entitySchedule  = "schedule"
	entityCoverage  = "coverage"
	entityAdherence = "adherence"
	entityFlexOffer = "flexoffer"
	entityWorkRule  = "workrulepolicy"
)

// kpiMessage is what one consumed message is: the event the projection keeps a note of and the fact it says.
type kpiMessage struct {
	event repository.KPIEvent
	fact  kpi.Fact
}

// kpiDecoder turns the data of one type into its fact.
type kpiDecoder struct {
	name     string
	entity   string
	required []string
	decode   func(d map[string]json.RawMessage, raw []byte) (kpi.Fact, error)
}

// kpiDecoders is the closed set of types the projection folds, by full `type`.
var kpiDecoders = func() map[string]kpiDecoder {
	m := map[string]kpiDecoder{}
	for _, d := range []kpiDecoder{
		{"ShiftScheduled", entityShift, []string{"scheduled_shift_id", "site", "shift_date", "shift_code", "version"}, decodeShift(false)},
		{"ShiftCancelled", entityShift, []string{"scheduled_shift_id", "site", "shift_date", "shift_code", "version"}, decodeShift(true)},
		{"AssociateScheduled", entitySchedule, assignmentFields, decodeAssignment(true)},
		{"AssociateUnscheduled", entitySchedule, assignmentFields, decodeAssignment(false)},
		{"CoverageEvaluated", entityCoverage, []string{"site", "scheduled_shift_id", "path_id", "required_heads", "scheduled_heads", "counted_heads", "version"}, decodeCoverage},
		{"CoverageGapDetected", entityCoverage, []string{"site", "scheduled_shift_id", "path_id", "gap_heads", "version"}, decodeGap},
		{"WorkRulePolicyChanged", entityWorkRule, []string{"site", "version"}, decodeWorkRule},
		{"ScheduleAdherenceMissed", entityAdherence, []string{"site", "scheduled_shift_id", "associate_id", "outcome", "version"}, decodeMiss},
		{"FlexOfferOpened", entityFlexOffer, offerFields, decodeOffer(false)},
		{"FlexOfferAccepted", entityFlexOffer, offerFields, decodeOffer(false)},
		{"FlexOfferClosed", entityFlexOffer, append([]string{"reason"}, offerFields...), decodeOffer(true)},
	} {
		m[cloudevents.Type(d.entity, d.name)] = d
	}
	return m
}()

var (
	assignmentFields = []string{"site", "associate_id", "scheduled_shift_id", "shift_start", "shift_end", "late", "version"}
	offerFields      = []string{"site", "flex_offer_id", "scheduled_shift_id", "path", "kind", "heads_offered", "heads_accepted", "version"}
)

// decodeKPI decodes raw as a CloudEvents 1.0 event. A type this projection does not fold is returned as not relevant (nil
// message); a type it folds is checked against the contract (the v1 dataschema of its own type, the required fields of its
// data, the time) and mapped to its fact. Every failure wraps kpi.ErrInvalidFact or cloudevents.ErrNotCloudEvent: a message
// no retry can fix, which the consumer sends to its dead-letter topic. Whether a value is a valid id or a head count is the
// fact's own Validate, run by the use case.
func decodeKPI(raw []byte) (*kpiMessage, error) {
	e, err := cloudevents.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("kpi: decode event: %w", cloudevents.ErrNotCloudEvent)
	}
	d, ok := kpiDecoders[e.Type()]
	if !ok {
		return nil, nil
	}
	bad := func(format string, args ...any) (*kpiMessage, error) {
		return nil, fmt.Errorf("%w: %s", kpi.ErrInvalidFact, fmt.Sprintf(format, args...))
	}
	if want := cloudevents.DataSchema(cloudevents.StreamEvents, d.name, 1); e.DataSchema() != want {
		return bad("dataschema %q, want %q", e.DataSchema(), want)
	}
	if e.Time().IsZero() {
		return bad("time is missing")
	}
	var fields map[string]json.RawMessage
	if err := e.DataAs(&fields); err != nil {
		return bad("data is not an object")
	}
	for _, name := range d.required {
		if v, present := fields[name]; !present || string(v) == "null" {
			return bad("%s is missing", name)
		}
	}
	fact, err := d.decode(fields, e.Data())
	if err != nil {
		return bad("%s", err.Error())
	}
	return &kpiMessage{event: repository.KPIEvent{ID: e.ID(), Type: e.Type(), Time: e.Time().UTC()}, fact: fact}, nil
}

// fieldReader reads typed fields of an object, remembering the first that is the wrong type (never quoting its value).
type fieldReader struct {
	d   map[string]json.RawMessage
	err error
}

func (r *fieldReader) text(name string) string {
	var v string
	r.into(name, &v)
	return v
}

func (r *fieldReader) number(name string) int {
	var v int
	r.into(name, &v)
	return v
}

func (r *fieldReader) big(name string) int64 {
	var v int64
	r.into(name, &v)
	return v
}

func (r *fieldReader) flag(name string) bool {
	var v bool
	r.into(name, &v)
	return v
}

func (r *fieldReader) instant(name string) time.Time {
	t, err := time.Parse(time.RFC3339, r.text(name))
	if err != nil && r.err == nil {
		r.err = fmt.Errorf("field %q is not an RFC 3339 instant", name)
	}
	return t
}

func (r *fieldReader) into(name string, dst any) {
	raw, present := r.d[name]
	if !present || r.err != nil {
		return
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		r.err = fmt.Errorf("field %q has the wrong JSON type", name)
	}
}

func decodeShift(cancelled bool) func(map[string]json.RawMessage, []byte) (kpi.Fact, error) {
	return func(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
		r := &fieldReader{d: d}
		date, derr := shared.ParseLocalDate(r.text("shift_date"))
		f := kpi.ShiftFact{
			Shift: shared.ScheduledShiftId(r.text("scheduled_shift_id")), Site: shared.SiteCode(r.text("site")), Date: date,
			Code: shared.ShiftCode(r.text("shift_code")), Cancelled: cancelled, Version: r.big("version"),
		}
		if r.err == nil && derr != nil {
			return nil, fmt.Errorf("field %q is not a calendar day", "shift_date")
		}
		return f, r.err
	}
}

func decodeAssignment(present bool) func(map[string]json.RawMessage, []byte) (kpi.Fact, error) {
	return func(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
		r := &fieldReader{d: d}
		f := kpi.AssignmentFact{
			Site: shared.SiteCode(r.text("site")), Shift: shared.ScheduledShiftId(r.text("scheduled_shift_id")),
			Associate: shared.AssociateId(r.text("associate_id")), Present: present, Late: r.flag("late"),
			Start: r.instant("shift_start"), End: r.instant("shift_end"), Version: r.big("version"),
		}
		return f, r.err
	}
}

// decodeCoverage reads CoverageEvaluated; its counted heads are the scheduled heads capped at the required ones, so a message
// that says otherwise breaks the contract.
func decodeCoverage(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
	r := &fieldReader{d: d}
	f := kpi.CoverageFact{
		Site: shared.SiteCode(r.text("site")), Shift: shared.ScheduledShiftId(r.text("scheduled_shift_id")), Path: shared.QualificationName(r.text("path_id")),
		Required: r.number("required_heads"), Published: r.number("scheduled_heads"), Version: r.big("version"),
	}
	if counted := r.number("counted_heads"); r.err == nil && counted != kpi.Counted(f.Required, f.Published) {
		return nil, fmt.Errorf("field %q is not the scheduled heads capped at the required heads", "counted_heads")
	}
	return f, r.err
}

// decodeGap reads CoverageGapDetected: only the width of the gap, and the version it was raised at.
func decodeGap(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
	r := &fieldReader{d: d}
	f := kpi.GapFact{
		Site: shared.SiteCode(r.text("site")), Shift: shared.ScheduledShiftId(r.text("scheduled_shift_id")), Path: shared.QualificationName(r.text("path_id")),
		Gap: r.number("gap_heads"), Version: r.big("version"),
	}
	return f, r.err
}

// decodeWorkRule reads WorkRulePolicyChanged, of which the projection keeps the optional regular shift only: a key that is
// absent (or null) is a site that defines none, and the other values of the policy are not read.
func decodeWorkRule(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
	r := &fieldReader{d: d}
	f := kpi.WorkRuleFact{Site: shared.SiteCode(r.text("site")), Regular: r.number("regular_shift_minutes"), Version: r.big("version")}
	return f, r.err
}

func decodeMiss(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
	r := &fieldReader{d: d}
	f := kpi.MissFact{
		Site: shared.SiteCode(r.text("site")), Shift: shared.ScheduledShiftId(r.text("scheduled_shift_id")),
		Associate: shared.AssociateId(r.text("associate_id")), Outcome: kpi.Outcome(r.text("outcome")), Version: r.big("version"),
	}
	return f, r.err
}

func decodeOffer(closed bool) func(map[string]json.RawMessage, []byte) (kpi.Fact, error) {
	return func(d map[string]json.RawMessage, _ []byte) (kpi.Fact, error) {
		r := &fieldReader{d: d}
		f := kpi.OfferFact{
			Site: shared.SiteCode(r.text("site")), Offer: r.text("flex_offer_id"), Shift: shared.ScheduledShiftId(r.text("scheduled_shift_id")),
			Path: shared.QualificationName(r.text("path")), Kind: kpi.OfferKind(r.text("kind")),
			Offered: r.number("heads_offered"), Accepted: r.number("heads_accepted"), Closed: closed, Version: r.big("version"),
		}
		if closed {
			f.Reason = r.text("reason")
		}
		return f, r.err
	}
}
