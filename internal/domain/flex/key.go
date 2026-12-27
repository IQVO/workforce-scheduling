package flex

import (
	"bytes"
	"cmp"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// Key names what an offer is about: a scheduled shift and a process path, the key of one row of the coverage.
type Key struct {
	Shift shared.ScheduledShiftId
	Path  shared.QualificationName
}

// Compare orders keys by the bytes of the shift id and then of the path: the order every writer takes the locks of offers in.
func (k Key) Compare(o Key) int {
	return cmp.Or(cmp.Compare(k.Shift.String(), o.Shift.String()), bytes.Compare([]byte(k.Path), []byte(o.Path)))
}

// Key returns the shift and path the offer is about.
func (o *Offer) Key() Key { return Key{Shift: o.shift, Path: o.path} }
