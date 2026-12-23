package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ErrShiftExceedsSiteMaximum is returned when a window is longer than the maximum shift length
// of the site's work rule policy. The error names the limit and the length.
var ErrShiftExceedsSiteMaximum = errors.New("the shift is longer than the site's maximum shift")

// shiftTooLong is ErrShiftExceedsSiteMaximum with the numbers.
type shiftTooLong struct{ minutes, limit int }

func (e shiftTooLong) Error() string {
	return fmt.Sprintf("%s: %d minutes against a limit of %d minutes (max_shift_minutes)", ErrShiftExceedsSiteMaximum, e.minutes, e.limit)
}

// Unwrap lets errors.Is find the sentinel.
func (e shiftTooLong) Unwrap() error { return ErrShiftExceedsSiteMaximum }

// siteMaximum is the longest shift a site accepts, or zero when it has no policy (only the
// calendar ceiling applies).
type siteMaximum int

// siteMaximumOf reads the policy of the site through the repository, inside the unit of work the
// caller runs in. It is a plain read, no lock: a policy changed by another request after this read
// is judged by the next command. A site without a policy has no maximum.
func (s *Service) siteMaximumOf(ctx context.Context, site shared.SiteCode) (siteMaximum, error) {
	p, err := s.d.Rules.Get(ctx, site)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return 0, nil
	case err != nil:
		return 0, err
	default:
		return siteMaximum(p.MaxShiftMinutes()), nil
	}
}

// admits refuses a window longer than the maximum: a window exactly as long is accepted.
func (m siteMaximum) admits(w calendar.Window) error {
	if m == 0 {
		return nil
	}
	if w.End.Sub(w.Start) > time.Duration(m)*time.Minute {
		return shiftTooLong{minutes: int(w.End.Sub(w.Start) / time.Minute), limit: int(m)}
	}
	return nil
}

// requireWithinSiteMaximum judges the window of a shift of the site against its policy.
func (s *Service) requireWithinSiteMaximum(ctx context.Context, site shared.SiteCode, w calendar.Window) error {
	m, err := s.siteMaximumOf(ctx, site)
	if err != nil {
		return err
	}
	return m.admits(w)
}
