package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/application/views"
)

// FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value
// (trailing data, including a stray closing bracket, is never accepted), or empty (an absent document decodes as {}).
func FuzzDecodeStrictAcceptsOnlyOneJSONValue(f *testing.F) {
	for _, s := range []string{``, `{}`, `{"a":1}`, `{} {}`, `{}}`, `{}]`, `[1]`, `null`, `{"a":`, " \f"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var dst map[string]any
		if err := decodeStrict(raw, &dst); err != nil {
			return
		}
		if !json.Valid(raw) && len(bytes.TrimSpace(raw)) != 0 {
			t.Fatalf("decodeStrict accepted invalid JSON %q", raw)
		}
	})
}

// FuzzSkillArguments: the raw arguments of a skill never panic it, and over healthy reads the outcome is an answer or a 4xx
// problem, never the 500 internal-error one.
func FuzzSkillArguments(f *testing.F) {
	for _, s := range []string{
		`{"site":"WH1"}`, `{"site":"WH1","from":"2026-12-21","to":"2027-01-17"}`, `{"site":"WH1","limit":5}`, `{"site":"WH1","limit":0}`,
		`{"site":"WH1","limit":null}`, `{"site":"WH1","extra":1}`, ``, `null`, `[]`, `{"site":" "}`, `{"site":"WH1","limit":1e999}`,
		`{"flexOfferId":"x"}`, `{"timeOffId":"x"}`, `{"site":"WH1","adherenceStatus":"late","timeOffState":"APPROVED"}`,
		`{"site":"WH1","associateId":"EMP-1","from":"2026-12-21"}`, `{"site":"a/b"}`, `{"site":"WH1","pathId":"\u0000"}`,
	} {
		f.Add([]byte(s))
	}
	deps := Deps{Reads: emptyReads{}}
	f.Fuzz(func(t *testing.T, raw []byte) {
		ctx := context.Background()
		for name, run := range map[string]func() *problem{
			skillCoverageStatus:   func() *problem { _, p := deps.coverageStatus(ctx, raw); return p },
			skillAttendanceStatus: func() *problem { _, p := deps.attendanceStatus(ctx, raw); return p },
		} {
			if p := run(); p != nil && p.Status >= 500 {
				t.Fatalf("%s(%q) = problem %+v", name, raw, p)
			}
		}
	})
}

// emptyReads answers every read with nothing and refuses nothing: the fuzz input alone decides what is a problem.
type emptyReads struct{}

func (emptyReads) GetSchedule(context.Context, usecases.ScheduleRef) (views.ScheduleDetailView, error) {
	return views.ScheduleDetailView{}, nil
}

func (emptyReads) ListCoverage(context.Context, usecases.CoverageQuery) (views.CoveragePage, error) {
	return views.CoveragePage{}, nil
}

func (emptyReads) ListAdherence(context.Context, usecases.AdherenceQuery) (views.AdherencePage, error) {
	return views.AdherencePage{}, nil
}

func (emptyReads) GetTimeOff(context.Context, string) (views.TimeOffView, error) {
	return views.TimeOffView{}, nil
}

func (emptyReads) ListTimeOff(context.Context, usecases.TimeOffQuery) (views.TimeOffPage, error) {
	return views.TimeOffPage{}, nil
}

func (emptyReads) GetFlexOffer(context.Context, string) (views.FlexOfferDetailView, error) {
	return views.FlexOfferDetailView{}, nil
}

func (emptyReads) ListFlexOffers(context.Context, usecases.FlexQuery) (views.FlexOfferPage, error) {
	return views.FlexOfferPage{}, nil
}

// A roster of more assignments than the cap is cut at the cap, says so and still counts them all.
func TestAScheduleOverTheCapIsCutAndSaysSo(t *testing.T) {
	v := views.ScheduleDetailView{ScheduleView: views.ScheduleView{Site: "WH1", AssignmentCount: maxAssignments + 5}}
	for range maxAssignments + 5 {
		v.Assignments = append(v.Assignments, views.AssignmentView{AssociateId: "E", ScheduledShiftId: "S"})
	}
	got := toScheduleView(v)
	if len(got.Assignments) != maxAssignments || !got.AssignmentsTruncated || got.AssignmentCount != maxAssignments+5 {
		t.Fatalf("assignments = %d truncated=%v count=%d", len(got.Assignments), got.AssignmentsTruncated, got.AssignmentCount)
	}
	v.Assignments = v.Assignments[:maxAssignments]
	if got := toScheduleView(v); got.AssignmentsTruncated {
		t.Fatal("a roster exactly at the cap is not truncated")
	}
}

// A request at the size cap passes the size check and one byte over it does not.
func TestTheRequestSizeCapIsExact(t *testing.T) {
	pad := func(n int) []byte {
		head, tail := `{"skill":"coverage_status","arguments":{"site":"`, `"}}`
		return []byte(head + strings.Repeat("W", n-len(head)-len(tail)) + tail)
	}
	if overLimit(pad(maxRequestBytes)) {
		t.Error("a request of exactly the cap is refused")
	}
	if !overLimit(pad(maxRequestBytes + 1)) {
		t.Error("a request one byte over the cap is accepted")
	}
}
