package kafka

import (
	"fmt"

	"github.com/claudioed/workforce-scheduling/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// The contract this consumer reads, copied from the producer's own AsyncAPI (the pin under testdata/, held equal to the
// producer's develop by the pinned-contracts gate and by the contract test): the types and the dataschemas of
// workforce-management's AssociateShiftStarted and AssociateShiftEnded, v1, on its integration topic. A breaking change
// of the producer is a new type, never a mutation.
const (
	// AttendanceTopic is workforce-management's integration topic. It also carries ShiftPlanCommitted, which this
	// consumer deliberately ignores: it acts only on the two attendance types and commits past every other.
	AttendanceTopic = "warehouse.workforce.events"
	// AttendanceDLQTopicSuffix names the dead-letter topic relative to the consumed topic (<topic>.dlq).
	AttendanceDLQTopicSuffix = ".dlq"

	typeShiftStarted       = "com.warehouse.wes.workforce-management.associate.AssociateShiftStarted"
	typeShiftEnded         = "com.warehouse.wes.workforce-management.associate.AssociateShiftEnded"
	dataSchemaShiftStarted = "urn:warehouse:workforce-management:events:AssociateShiftStarted:v1"
	dataSchemaShiftEnded   = "urn:warehouse:workforce-management:events:AssociateShiftEnded:v1"
)

// attendanceData is the CloudEvents data of both attendance messages (snake_case). associate_id is required; site_code
// is absent when the producer does not know the site, and a pointer tells absent from empty.
type attendanceData struct {
	AssociateId *string `json:"associate_id"`
	SiteCode    *string `json:"site_code"`
}

// decodedAttendance is one decoded message: relevant is false for every type other than the two attendance ones.
type decodedAttendance struct {
	rec      adherence.Record
	relevant bool
}

// attendanceKinds maps each consumed type to the kind of fact and the dataschema it must carry.
var attendanceKinds = map[string]struct {
	kind       adherence.Kind
	dataSchema string
}{
	typeShiftStarted: {adherence.Started, dataSchemaShiftStarted},
	typeShiftEnded:   {adherence.Ended, dataSchemaShiftEnded},
}

// decodeAttendance decodes raw as a CloudEvents 1.0 event read from a message with the Kafka key key. Any other type is
// returned as not relevant; an attendance message is checked against the contract (the v1 dataschema of its own type,
// the associate, the subject and the key equal to the associate id, a site that is absent or a non-empty value, a real
// event time) and mapped to a record. Every failure wraps adherence.ErrInvalidAttendance or cloudevents.ErrNotCloudEvent:
// a message no retry can fix, which the consumer sends to its dead-letter topic. Whether the associate and the site are
// valid ids, and whether the time is not ahead of the clock, is the use case's to say (Record.Validate).
func decodeAttendance(raw, key []byte) (decodedAttendance, error) {
	e, err := cloudevents.Decode(raw)
	if err != nil {
		return decodedAttendance{}, fmt.Errorf("attendance: decode event: %w", cloudevents.ErrNotCloudEvent)
	}
	want, ok := attendanceKinds[e.Type()]
	if !ok {
		return decodedAttendance{}, nil
	}
	bad := func(format string, args ...any) (decodedAttendance, error) {
		return decodedAttendance{}, fmt.Errorf("%w: %s", adherence.ErrInvalidAttendance, fmt.Sprintf(format, args...))
	}
	if e.DataSchema() != want.dataSchema {
		return bad("dataschema %q, want %q", e.DataSchema(), want.dataSchema)
	}
	var d attendanceData
	if err := e.DataAs(&d); err != nil {
		return bad("decode data: %s", decodeReason(e.Data(), new(attendanceData)))
	}
	if d.AssociateId == nil {
		return bad("associate_id is missing")
	}
	if e.Subject() != *d.AssociateId || string(key) != *d.AssociateId {
		return bad("the subject and the message key must both be the associate id")
	}
	if e.Time().IsZero() {
		return bad("time is missing")
	}
	rec := adherence.Record{ID: e.ID(), Associate: shared.AssociateId(*d.AssociateId), Kind: want.kind, At: e.Time()}
	if d.SiteCode != nil {
		if *d.SiteCode == "" {
			return bad("site_code is present and empty (the producer omits it instead)")
		}
		rec.Site = shared.SiteCode(*d.SiteCode)
	}
	return decodedAttendance{rec: rec.Normalised(), relevant: true}, nil
}
