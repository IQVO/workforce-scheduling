package calendar_test

import (
	"errors"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

// The two sentinels repositories return are told apart by errors.Is and keep their messages.
func TestRepositorySentinels(t *testing.T) {
	if errors.Is(calendar.ErrConcurrentUpdate, calendar.ErrShiftAlreadyScheduled) || errors.Is(calendar.ErrShiftAlreadyScheduled, calendar.ErrConcurrentUpdate) {
		t.Fatal("the two repository sentinels must be distinct")
	}
	if got, want := calendar.ErrConcurrentUpdate.Error(), "the record was changed by another request"; got != want {
		t.Fatalf("ErrConcurrentUpdate = %q, want %q", got, want)
	}
	if got, want := calendar.ErrShiftAlreadyScheduled.Error(), "a shift with that site, date and code is already scheduled"; got != want {
		t.Fatalf("ErrShiftAlreadyScheduled = %q, want %q", got, want)
	}
}
