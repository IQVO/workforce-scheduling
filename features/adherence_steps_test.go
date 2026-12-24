package features_test

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// attendance is the state of the adherence scenarios: the id and the fact last delivered and the outcome the use case that
// applies a fact gave it.
type attendance struct {
	seq     int
	lastID  string
	last    adherence.Record
	outcome string
}

func (w *world) attendanceState() *attendance {
	if w.attendance == nil {
		w.attendance = &attendance{}
	}
	return w.attendance
}

// report applies an attendance fact through the use case the Kafka consumer drives, over the twin of the scenario.
func (w *world) report(id string, r adherence.Record) error {
	a := w.attendanceState()
	rec := &usecases.RecordAttendance{
		Attendance: w.store.AttendanceCopy(), Consumed: w.store.ConsumedEvents(), UoW: w.store, Clock: w.clock,
		Adherence: usecases.NewAdherenceProjector(w.store.Adherence(), w.store, adherenceDefaults()),
	}
	r.ID = id
	outcome, err := rec.Execute(context.Background(), r)
	if err != nil {
		return err
	}
	a.lastID, a.last, a.outcome = id, r, outcome
	return nil
}

func (w *world) reportNew(who, site string, kind adherence.Kind, at string) error {
	when, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return err
	}
	a := w.attendanceState()
	a.seq++
	return w.report(fmt.Sprintf("fact-%d", a.seq), adherence.Record{Associate: shared.AssociateId(who), Site: shared.SiteCode(site), Kind: kind, At: when})
}

func (w *world) adherenceOf(who, code, date string) (map[string]any, int, error) {
	id, err := w.shiftOf(code, date)
	if err != nil {
		return nil, 0, err
	}
	a := w.send("GET", "/adherence/"+id+"/"+who, "", "")
	return w.object(), a.status, nil
}

// adherenceEvents are the ScheduleAdherenceMissed announcements, in order.
func (w *world) adherenceEvents() ([]map[string]any, error) {
	all, err := w.announced()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, e := range all {
		if e["name"] == "ScheduleAdherenceMissed" {
			out = append(out, e["data"].(map[string]any))
		}
	}
	return out, nil
}

func registerAdherence(sc *godog.ScenarioContext, w *world) {
	registerAdherenceFacts(sc, w)
	registerAdherenceRows(sc, w)
	registerAdherenceAnnouncements(sc, w)
}

func registerAdherenceFacts(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^"([^"]*)" is reported starting a shift at site "([^"]*)" at "([^"]*)"$`, func(who, site, at string) error {
		return w.reportNew(who, site, adherence.Started, at)
	})
	sc.Step(`^"([^"]*)" is reported ending a shift at site "([^"]*)" at "([^"]*)"$`, func(who, site, at string) error {
		return w.reportNew(who, site, adherence.Ended, at)
	})
	sc.Step(`^"([^"]*)" is reported starting a shift with no site at "([^"]*)"$`, func(who, at string) error {
		return w.reportNew(who, "", adherence.Started, at)
	})
	sc.Step(`^the same attendance fact is delivered again$`, func() error {
		a := w.attendanceState()
		return w.report(a.lastID, a.last)
	})
	sc.Step(`^the attendance outcome is "([^"]*)"$`, func(want string) error {
		if got := w.attendanceState().outcome; got != want {
			return fmt.Errorf("outcome = %q, want %q", got, want)
		}
		return nil
	})
	sc.Step(`^the sweeper runs$`, func() error {
		s := &usecases.SweepAdherence{Store: w.store.Adherence(), Events: w.store, UoW: w.store, Clock: w.clock, Config: adherenceDefaults()}
		_, err := s.Pass(context.Background())
		return err
	})
	sc.Step(`^(\d+) attendance facts? names? no site$`, func(n int) error {
		a := w.send("GET", "/adherence/unmatched", "", "")
		if got := w.object()["count"]; a.status != 200 || got != float64(n) {
			return fmt.Errorf("unmatched = %d %s, want %d", a.status, a.body, n)
		}
		return nil
	})
}

func registerAdherenceRows(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the adherence of "([^"]*)" on the "([^"]*)" shift of "([^"]*)" does not exist yet$`, func(who, code, date string) error {
		_, status, err := w.adherenceOf(who, code, date)
		if err != nil {
			return err
		}
		if status != 404 || w.problemSlug() != "adherence-not-found" {
			return fmt.Errorf("answer = %d %s, want 404 adherence-not-found", status, w.last.body)
		}
		return nil
	})
	sc.Step(`^the adherence of "([^"]*)" on the "([^"]*)" shift of "([^"]*)" is "([^"]*)" at version (\d+)$`, func(who, code, date, status string, version int) error {
		row, answer, err := w.adherenceOf(who, code, date)
		if err != nil {
			return err
		}
		if answer != 200 || row["status"] != status || row["version"] != float64(version) {
			return fmt.Errorf("adherence = %d %v, want %s at version %d", answer, row, status, version)
		}
		return nil
	})
	sc.Step(`^"([^"]*)" was late by (\d+) minutes$`, func(who string, minutes int) error { return w.minutesOf(who, "minutes_late", minutes) })
	sc.Step(`^"([^"]*)" left (\d+) minutes early$`, func(who string, minutes int) error { return w.minutesOf(who, "minutes_early", minutes) })
}

func (w *world) minutesOf(who, field string, want int) error {
	row, answer, err := w.adherenceOf(who, "DAY", "2026-12-28")
	if err != nil {
		return err
	}
	if answer != 200 || row[field] != float64(want) {
		return fmt.Errorf("%s = %v (answer %d), want %d", field, row[field], answer, want)
	}
	return nil
}

func registerAdherenceAnnouncements(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the adherence announcements are "([^"]*)"$`, func(list string) error {
		evs, err := w.adherenceEvents()
		if err != nil {
			return err
		}
		var got []string
		for _, d := range evs {
			got = append(got, fmt.Sprintf("%v %v at version %v", d["outcome"], d["associate_id"], d["version"]))
		}
		if strings.Join(got, ", ") != list {
			return fmt.Errorf("adherence announcements = %q, want %q", strings.Join(got, ", "), list)
		}
		return nil
	})
	sc.Step(`^no adherence announcement was made$`, func() error {
		evs, err := w.adherenceEvents()
		if err != nil || len(evs) != 0 {
			return fmt.Errorf("adherence announcements = %v, %v", evs, err)
		}
		return nil
	})
}
