package repository

import (
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// KPIEvent is what a projection keeps of a CloudEvents message it applied: the id it dedupes on, the full type and the
// time of the occurrence (the freshness of the reports is read from it). It carries no payload.
type KPIEvent struct {
	ID   string
	Type string
	Time time.Time
}

// KPICursor is a place in the order of a report: the date (or week) of a row and, where a day holds several rows, the key
// that orders them (the path, or the shift code). The zero value is "from the start".
type KPICursor struct {
	Date shared.LocalDate
	Key  string
}

// KPIFilter asks a report store for one site over a window. Limit is the most rows to return (the store returns what it is
// asked for and no more; the caller adds one to know whether a page follows); After is the place the page starts strictly
// after; AsOf is the instant the adherence counts heads that have started (a shift that has not begun has no miss to
// count).
type KPIFilter struct {
	Site   shared.SiteCode
	Window kpi.Window
	After  KPICursor
	Limit  int
	AsOf   time.Time
}
