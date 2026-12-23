package events

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/profile"
)

// qualificationGrantedData is the payload of QualificationGranted: the qualification with its whole window,
// whether it is new or renewed, and the version of the profile the command produced. valid_until is left
// out when the qualification does not expire. An associate is an opaque id: no name, contact or pay.
type qualificationGrantedData struct {
	AssociateID   string `json:"associate_id"`
	Qualification string `json:"qualification"`
	ValidFrom     string `json:"valid_from"`
	ValidUntil    string `json:"valid_until,omitempty"`
	Version       int64  `json:"version"`
	OccurredAt    string `json:"occurred_at"`
}

// qualificationRevokedData is the payload of QualificationRevoked. It has no window.
type qualificationRevokedData struct {
	AssociateID   string `json:"associate_id"`
	Qualification string `json:"qualification"`
	Version       int64  `json:"version"`
	OccurredAt    string `json:"occurred_at"`
}

func grantedData(v profile.QualificationGranted) qualificationGrantedData {
	out := qualificationGrantedData{
		AssociateID: v.AssociateId.String(), Qualification: v.Qualification.String(), ValidFrom: v.ValidFrom.String(),
		Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
	if !v.ValidUntil.IsZero() {
		out.ValidUntil = v.ValidUntil.String()
	}
	return out
}

func revokedData(v profile.QualificationRevoked) qualificationRevokedData {
	return qualificationRevokedData{
		AssociateID: v.AssociateId.String(), Qualification: v.Qualification.String(),
		Version: int64(v.Version), OccurredAt: occurredAt(v.OccurredAt),
	}
}

// occurredAt is the UTC instant of the event in RFC 3339, with the fraction when there is one: it is the
// very instant the envelope carries in `time`.
func occurredAt(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
