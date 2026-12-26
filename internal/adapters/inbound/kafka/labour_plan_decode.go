package kafka

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/domain/coverage"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The contract this consumer reads, copied from the producer's own AsyncAPI (the pin under testdata/, held equal to
// the producer's develop by the pinned-contracts gate and by the contract test): the type and the dataschema of
// warehouse-planning's LabourPlanCommitted, v1. A breaking change of the producer is a new type, never a mutation.
const (
	// LabourPlanTopic is warehouse-planning's integration topic. It also carries the capacity, shortage, forecast and
	// drift events: this consumer acts only on typeLabourPlanCommitted and commits past every other type.
	LabourPlanTopic = "warehouse.warehouse-planning.events"
	// LabourPlanDLQTopicSuffix names the dead-letter topic relative to the consumed topic (<topic>.dlq).
	LabourPlanDLQTopicSuffix = ".dlq"

	typeLabourPlanCommitted       = "com.warehouse.wes.warehouse-planning.labourplan.LabourPlanCommitted"
	dataSchemaLabourPlanCommitted = "urn:warehouse:warehouse-planning:events:LabourPlanCommitted:v1"
)

// labourPlanCommittedData is the CloudEvents data of LabourPlanCommitted (snake_case). Every field the contract
// requires is a pointer: a missing value is a broken contract, never a zero. installed_stations and the rate are
// required by the contract and checked, but not kept. scheduled_shift_id is optional and absent when the plan names
// none; shift_start is optional too.
type labourPlanCommittedData struct {
	SiteId            *string  `json:"site_id"`
	ShiftId           *string  `json:"shift_id"`
	PathId            *string  `json:"path_id"`
	PlannedHeads      *int     `json:"planned_heads"`
	RateUnitsPerHour  *float64 `json:"rate_units_per_hour"`
	Hours             *float64 `json:"hours"`
	InstalledStations *int     `json:"installed_stations"`
	ShiftStart        *string  `json:"shift_start"`
	HeadsSource       *string  `json:"heads_source"`
	ScheduledShiftId  *string  `json:"scheduled_shift_id"`
	Version           *int64   `json:"version"`
}

// decodedPlan is one decoded message: relevant is false for every type other than LabourPlanCommitted.
type decodedPlan struct {
	id       string
	req      coverage.Requirement
	relevant bool
}

// decodeLabourPlan decodes raw as a CloudEvents 1.0 event read from a message with the Kafka key key. Any other type
// is returned as not relevant; a LabourPlanCommitted is checked against the contract (the v1 dataschema, every
// required field, the subject and the key equal to site/shift/path, the shift start a real instant) and mapped to a
// validated requirement. Every failure wraps ErrInvalidRequirement or cloudevents.ErrNotCloudEvent: a message no retry
// can fix, which the consumer sends to its dead-letter topic.
func decodeLabourPlan(raw, key []byte) (decodedPlan, error) {
	e, err := cloudevents.Decode(raw)
	if err != nil {
		return decodedPlan{}, fmt.Errorf("labour plan: decode event: %w", cloudevents.ErrNotCloudEvent)
	}
	if e.Type() != typeLabourPlanCommitted {
		return decodedPlan{}, nil
	}
	bad := func(format string, args ...any) (decodedPlan, error) {
		return decodedPlan{}, fmt.Errorf("%w: %s", coverage.ErrInvalidRequirement, fmt.Sprintf(format, args...))
	}
	if e.DataSchema() != dataSchemaLabourPlanCommitted {
		return bad("dataschema %q, want %q", e.DataSchema(), dataSchemaLabourPlanCommitted)
	}
	var d labourPlanCommittedData
	if err := e.DataAs(&d); err != nil {
		return bad("decode data: %s", decodeReason(e.Data(), new(labourPlanCommittedData)))
	}
	req, err := d.requirement()
	if err != nil {
		return decodedPlan{}, err
	}
	if want := req.Key.String(); e.Subject() != want || string(key) != want {
		return bad("the subject and the message key must both be site_id/shift_id/path_id (the producer's ordering key)")
	}
	if err := req.Validate(); err != nil {
		return decodedPlan{}, err
	}
	return decodedPlan{id: e.ID(), req: req.Normalised(), relevant: true}, nil
}

// requirement maps the data to a requirement, refusing a contract field that is missing.
func (d labourPlanCommittedData) requirement() (coverage.Requirement, error) {
	missing := func(name string) (coverage.Requirement, error) {
		return coverage.Requirement{}, fmt.Errorf("%w: %s is missing", coverage.ErrInvalidRequirement, name)
	}
	if d.SiteId == nil || d.ShiftId == nil || d.PathId == nil {
		return missing("site_id, shift_id or path_id")
	}
	if d.PlannedHeads == nil || d.Hours == nil || d.RateUnitsPerHour == nil || d.InstalledStations == nil {
		return missing("planned_heads, rate_units_per_hour, hours or installed_stations")
	}
	if d.HeadsSource == nil || d.Version == nil {
		return missing("heads_source or version")
	}
	if !(*d.RateUnitsPerHour > 0) || *d.InstalledStations < 0 {
		return coverage.Requirement{}, fmt.Errorf("%w: rate_units_per_hour must be above zero and installed_stations not negative", coverage.ErrInvalidRequirement)
	}
	req := coverage.Requirement{
		Key:          coverage.PlanKey{Site: shared.SiteCode(*d.SiteId), ShiftId: *d.ShiftId, Path: shared.QualificationName(*d.PathId)},
		PlannedHeads: *d.PlannedHeads, Hours: *d.Hours, HeadsSource: coverage.HeadsSource(*d.HeadsSource), Version: *d.Version,
	}
	return d.withOptionals(req)
}

// withOptionals adds the two optional fields, each only when present: a scheduled shift that is present is not empty
// (the producer omits it instead), a shift start is an RFC 3339 instant.
func (d labourPlanCommittedData) withOptionals(req coverage.Requirement) (coverage.Requirement, error) {
	if d.ScheduledShiftId != nil {
		req.ScheduledShift = shared.ScheduledShiftId(*d.ScheduledShiftId)
		if *d.ScheduledShiftId == "" {
			return coverage.Requirement{}, fmt.Errorf("%w: scheduled_shift_id is present and empty (the producer omits it instead)", coverage.ErrInvalidRequirement)
		}
	}
	if d.ShiftStart != nil {
		at, err := time.Parse(time.RFC3339, *d.ShiftStart)
		if err != nil {
			return coverage.Requirement{}, fmt.Errorf("%w: shift_start is not an RFC 3339 instant", coverage.ErrInvalidRequirement)
		}
		if at.IsZero() {
			// the model reads the zero time as "no shift start": a plan that says it starts then is malformed, never stored as a
			// start that quietly turns into none
			return coverage.Requirement{}, fmt.Errorf("%w: shift_start is the zero instant, which stands for no start (omit the field instead)", coverage.ErrInvalidRequirement)
		}
		req.ShiftStart = at
	}
	return req, nil
}
