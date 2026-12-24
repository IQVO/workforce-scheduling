package coverage

import (
	"bytes"
	"cmp"
	"errors"
	"slices"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrInvalidRequirement is returned for a requirement that breaks the published contract of
// LabourPlanCommitted. No retry can fix it: a consumer sends the message to its dead-letter topic.
var ErrInvalidRequirement = errors.New("invalid labour requirement")

// Key names one row of the coverage: a scheduled shift and the process path worked on it. The path is compared
// byte for byte with the intended path of an assignment, case included.
type Key struct {
	Shift shared.ScheduledShiftId
	Path  shared.QualificationName
}

// Valid reports whether both parts are well formed.
func (k Key) Valid() bool { return k.Shift.Valid() && k.Path.Valid() }

// Compare orders keys by the bytes of the shift id and then of the path: the order every writer takes the locks of
// the rows in, and the order a listing is served in.
func (k Key) Compare(o Key) int {
	return cmp.Or(cmp.Compare(k.Shift.String(), o.Shift.String()), bytes.Compare([]byte(k.Path), []byte(o.Path)))
}

// Target is a key to recompute with the site the row belongs to when it has to be created: the site of the
// roster that changed, or of the plan that arrived.
type Target struct {
	Key  Key
	Site shared.SiteCode
}

// Normalise returns the targets without repeats, in the byte order of their keys. A key named twice keeps the
// first site it was named with. Writers that lock the rows of a set take them in this order, so two of them never
// wait for each other in a circle.
func Normalise(targets []Target) []Target {
	out := make([]Target, 0, len(targets))
	for _, t := range targets {
		if !slices.ContainsFunc(out, func(o Target) bool { return o.Key == t.Key }) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b Target) int { return a.Key.Compare(b.Key) })
	return out
}
