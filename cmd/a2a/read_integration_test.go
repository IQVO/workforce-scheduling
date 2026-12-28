//go:build integration

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// The binary serves the card of the environment: the public URL it was given, at the well-known path, with the two skills.
func TestTheBootedAgentServesItsCardWithTheURLOfItsEnvironment(t *testing.T) {
	b := boot(t)
	status, raw := b.get("/.well-known/agent-card.json")
	if status != 200 {
		t.Fatalf("GET agent card = %d", status)
	}
	var card struct {
		SupportedInterfaces []struct{ URL string } `json:"supportedInterfaces"`
		Skills              []struct{ ID string }  `json:"skills"`
	}
	must(t, json.Unmarshal(raw, &card))
	if len(card.SupportedInterfaces) != 1 || card.SupportedInterfaces[0].URL != advertisedURL {
		t.Fatalf("card interfaces = %+v, want %s", card.SupportedInterfaces, advertisedURL)
	}
	if len(card.Skills) != 2 || card.Skills[0].ID != "coverage_status" || card.Skills[1].ID != "attendance_status" {
		t.Fatalf("card skills = %+v", card.Skills)
	}
	if strings.Contains(string(raw), "localhost") || strings.Contains(string(raw), "127.0.0.1") {
		t.Fatalf("the card holds a local address: %s", raw)
	}
	if status, _ := b.get("/healthz"); status != 200 {
		t.Fatalf("GET /healthz = %d", status)
	}
}

// The coverage family on real Postgres: the roster, the open gap and the open offer written by the use cases come back through
// the skill, and the reads move nothing.
func TestTheCoverageStatusSkillReadsWhatTheUseCasesWroteAndWritesNothing(t *testing.T) {
	b := boot(t)
	shiftA, _, from, to := b.seed()
	opens := time.Now().UTC().Truncate(time.Minute).Format(time.RFC3339)
	closes := day(5) + "T08:00:00Z"
	offer, err := b.uc.Flex.OpenFlexOffer(context.Background(), usecases.OpenFlexOfferCmd{
		Site: "WH1", ScheduledShiftId: shiftA, Path: "PICK", Kind: "VET", Heads: 1, OpensAt: opens, ClosesAt: closes, Reason: "UNDERSTAFFED",
	})
	must(t, err)
	before := b.footprint()

	got := b.ask("coverage_status", map[string]any{"site": "WH1", "from": from, "to": to})
	s := got.section(t, "coverageStatus")
	sched := s["schedule"].(map[string]any)
	if sched["status"] != "PUBLISHED" || sched["assignmentCount"].(float64) != 2 || len(sched["assignments"].([]any)) != 2 {
		t.Fatalf("schedule = %+v", sched)
	}
	wantOne(t, "open gap", s["openGaps"].([]any), "scheduledShiftId", shiftA)
	if gaps := s["openGaps"].([]any); gaps[0].(map[string]any)["gapHeads"].(float64) != 1 {
		t.Fatalf("open gaps = %+v", gaps)
	}
	wantOne(t, "open offer", s["openFlexOffers"].([]any), "id", offer.Id)

	one := b.ask("coverage_status", map[string]any{"flexOfferId": offer.Id}).section(t, "flexOffer")
	if one["id"] != offer.Id || one["headsOffered"].(float64) != 1 {
		t.Fatalf("offer = %+v", one)
	}

	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"site": "WH1", "from": day(30), "to": day(35)}, "work-schedule-not-found"},
		{map[string]any{"flexOfferId": "0194f3c2-7b1a-7c3e-8a5d-000000000999"}, "flex-offer-not-found"},
	} {
		if p := b.ask("coverage_status", c.args).Problem; p == nil || !strings.HasSuffix(p.Type, "/"+c.want) {
			t.Errorf("%v: problem = %+v, want %s", c.args, p, c.want)
		}
	}
	if after := b.footprint(); after != before {
		t.Fatalf("the reads moved the database: %s -> %s", before, after)
	}
}

// The attendance family on real Postgres: the adherence rows of a published roster and a time off request, then its approval.
func TestTheAttendanceStatusSkillReadsWhatTheUseCasesWroteAndWritesNothing(t *testing.T) {
	b := boot(t)
	b.seed()
	v, err := b.uc.TimeOff.RequestTimeOff(context.Background(), usecases.RequestTimeOffCmd{
		Site: "WH1", AssociateId: "EMP-ITEST-A", Reason: "ANNUAL_LEAVE", Zone: "UTC", FromDate: day(40), ToDate: day(41),
	})
	must(t, err)
	before := b.footprint()

	s := b.ask("attendance_status", map[string]any{"site": "WH1"}).section(t, "attendanceStatus")
	if rows := s["adherence"].([]any); len(rows) != 2 || s["adherenceByStatus"].(map[string]any)["pending"].(float64) != 2 {
		t.Fatalf("adherence = %+v", s)
	}
	reqs := s["timeOff"].([]any)
	if len(reqs) != 1 || reqs[0].(map[string]any)["id"] != v.Id || reqs[0].(map[string]any)["state"] != "REQUESTED" {
		t.Fatalf("time off = %+v", reqs)
	}

	one := b.ask("attendance_status", map[string]any{"timeOffId": v.Id}).section(t, "timeOffRequest")
	if one["id"] != v.Id || one["associateId"] != "EMP-ITEST-A" {
		t.Fatalf("request = %+v", one)
	}
	if p := b.ask("attendance_status", map[string]any{"timeOffId": "0194f3c2-7b1a-7c3e-8a5d-000000000999"}).Problem; p == nil || p.Status != 404 {
		t.Fatalf("an unknown request = %+v", p)
	}
	if after := b.footprint(); after != before {
		t.Fatalf("the reads moved the database: %s -> %s", before, after)
	}

	// The state the use case moves is the state the skill reads next.
	_, err = b.uc.TimeOff.ApproveTimeOff(context.Background(), v.Id)
	must(t, err)
	if got := b.ask("attendance_status", map[string]any{"timeOffId": v.Id}).section(t, "timeOffRequest"); got["state"] != "APPROVED" {
		t.Fatalf("after the approval = %+v", got)
	}
}

// wantOne fails unless list holds exactly one row whose field is want.
func wantOne(t *testing.T, what string, list []any, field, want string) {
	t.Helper()
	if len(list) != 1 || list[0].(map[string]any)[field] != want {
		t.Fatalf("%s = %+v, want one with %s %s", what, list, field, want)
	}
}
