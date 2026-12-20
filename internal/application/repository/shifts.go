// Package repository holds the plain value types the repository ports exchange with their
// adapters: filters and keyset positions. It declares no behaviour.
package repository

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// ShiftFilter narrows a listing of scheduled shifts. A zero field narrows nothing, except
// Limit, which must be positive. From and To are local dates, both inclusive. The listing is
// ordered by (date, start instant, id) ascending and starts strictly after After.
type ShiftFilter struct {
	Site   shared.SiteCode
	From   shared.LocalDate
	To     shared.LocalDate
	Code   shared.ShiftCode
	Status calendar.ShiftStatus
	Limit  int
	After  *ShiftAfter
}

// ShiftAfter is the keyset position a page starts after: the sort key of the last row of the
// previous page.
type ShiftAfter struct {
	Date  shared.LocalDate
	Start time.Time
	Id    shared.ScheduledShiftId
}
