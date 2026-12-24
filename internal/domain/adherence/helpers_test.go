package adherence_test

import (
	"fmt"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

var (
	t0    = time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC) // the scheduled start of the shift under test
	t0End = t0.Add(8 * time.Hour)
	cfg   = collecting() // 10m grace, 60m no show, 10m early leave, the facts of the floor are collected
)

// collecting is the default configuration of a deployment that runs the attendance consumer.
func collecting() adherence.Config {
	c := adherence.DefaultConfig()
	c.FactsCollected = true
	return c
}

const (
	shiftA = shared.ScheduledShiftId("11111111-1111-7111-8111-111111111111")
	shiftB = shared.ScheduledShiftId("22222222-2222-7222-8222-222222222222")
	ann    = shared.AssociateId("A-1001")
)

func at(d time.Duration) time.Time { return t0.Add(d) }

func asg(shift shared.ScheduledShiftId, who shared.AssociateId, start, end time.Time) adherence.Assignment {
	return adherence.Assignment{
		Key: adherence.Key{Shift: shift, Associate: who}, Site: "WH1", From: day("2026-03-02"), To: day("2026-03-08"), Start: start, End: end,
	}
}

func ev(id string, kind adherence.Kind, who shared.AssociateId, t time.Time) adherence.Attendance {
	return adherence.Attendance{ID: id, Associate: who, Kind: kind, At: t}
}

func start(t time.Time) adherence.Attendance {
	return ev(fmt.Sprint("s", t.UnixNano()), adherence.Started, ann, t)
}
func end(t time.Time) adherence.Attendance {
	return ev(fmt.Sprint("e", t.UnixNano()), adherence.Ended, ann, t)
}

func day(s string) shared.LocalDate {
	d, err := shared.ParseLocalDate(s)
	if err != nil {
		panic(err)
	}
	return d
}
