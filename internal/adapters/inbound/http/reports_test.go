package http_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gopkg.in/yaml.v3"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/repository"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/kpi"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

const reportShift = shared.ScheduledShiftId("0194f3c2-7b1a-7c3e-8a5d-1234567890ab")

var reportsNow = time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)

// seededReports is a reports router over the in-memory twin holding one started shift with a gap, a stability change, a miss and
// a VET that filled.
func seededReports(t *testing.T) http.Handler {
	t.Helper()
	store := memory.NewKPIStore()
	apply := usecases.ProjectKPI{Store: store}
	day := shared.LocalDate{Year: 2027, Month: 1, Day: 4}
	start := time.Date(2027, 1, 4, 6, 0, 0, 0, time.UTC)
	for i, f := range []kpi.Fact{
		kpi.ShiftFact{Shift: reportShift, Site: "WH1", Date: day, Code: "DAY", Version: 1},
		kpi.CoverageFact{Site: "WH1", Shift: reportShift, Path: "PICK", Required: 10, Published: 8, Version: 1},
		kpi.GapFact{Site: "WH1", Shift: reportShift, Path: "PICK", Gap: 2, Version: 1},
		kpi.WorkRuleFact{Site: "WH1", Regular: 420, Version: 1},
		kpi.AssignmentFact{Site: "WH1", Shift: reportShift, Associate: "EMP-1", Present: true, Late: true, Start: start, End: start.Add(8 * time.Hour), Version: 1},
		kpi.AssignmentFact{Site: "WH1", Shift: reportShift, Associate: "EMP-2", Present: true, Start: start, End: start.Add(8 * time.Hour), Version: 1},
		kpi.MissFact{Site: "WH1", Shift: reportShift, Associate: "EMP-2", Outcome: kpi.OutcomeNoShow, Version: 1},
		kpi.MissFact{Site: "WH1", Shift: reportShift, Associate: "EMP-1", Outcome: kpi.OutcomeLate, Version: 1},
		kpi.OfferFact{Site: "WH1", Offer: "o1", Shift: reportShift, Path: "PICK", Kind: kpi.KindVET, Offered: 2, Accepted: 2, Closed: true, Reason: "FILLED", Version: 3},
	} {
		ev := repository.KPIEvent{ID: fmt.Sprintf("e%d", i), Type: "t", Time: reportsNow.Add(-30 * time.Second)}
		if _, err := apply.Execute(context.Background(), ev, f); err != nil {
			t.Fatal(err)
		}
	}
	return inboundhttp.NewReportsRouter(&inboundhttp.ReportsServer{Reports: &usecases.KPIReports{Reader: store, Clock: memory.NewFixedClock(reportsNow)}})
}

func getReport(t *testing.T, h http.Handler, target string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: %d %q: %v", target, rec.Code, rec.Body.String(), err)
	}
	return rec, body
}

const window = "site=WH1&from=2027-01-01&to=2027-01-31"

// firstRow is the first item of a list report.
func firstRow(t *testing.T, h http.Handler, path string) map[string]any {
	t.Helper()
	_, body := getReport(t, h, path+"?"+window)
	items, _ := body["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("%s answered no rows: %v", path, body)
	}
	return items[0].(map[string]any)
}

func TestTheCoverageReportAnswersTheHeadsAsAggregatesWithTheFleetHeaders(t *testing.T) {
	h := seededReports(t)
	rec, body := getReport(t, h, "/reports/coverage?"+window)
	row := body["items"].([]any)[0].(map[string]any)
	want := map[string]any{"shift_date": "2027-01-04", "path_id": "PICK", "required_heads": 10.0, "scheduled_heads": 8.0, "counted_heads": 8.0, "gap_heads": 2.0, "surplus_heads": 0.0, "coverage": 0.8, "gap_alerts": 1.0}
	if rec.Code != 200 || !reflect.DeepEqual(row, want) {
		t.Errorf("coverage = %d %v, want %v", rec.Code, row, want)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("headers = %v", rec.Header())
	}
}

func TestTheAdherenceAndFlexReportsAnswerCountsAndRatesWithNullForNothing(t *testing.T) {
	h := seededReports(t)
	if row := firstRow(t, h, "/reports/adherence"); row["scheduled_heads"] != 2.0 || row["no_shows"] != 1.0 || row["late_starts"] != 1.0 || row["no_show_rate"] != 0.5 || row["miss_rate"] != 1.0 {
		t.Errorf("adherence = %v", row)
	}
	if row := firstRow(t, h, "/reports/flex"); row["vet_fill_rate"] != 1.0 || row["vet_offers_filled"] != 1.0 || row["vto_uptake"] != nil {
		t.Errorf("flex = %v: a rate over nothing is null", row)
	}
}

func TestTheStabilityAndFreshnessReportsAnswerTheWeekAndTheLag(t *testing.T) {
	h := seededReports(t)
	if row := firstRow(t, h, "/reports/stability"); row["week_start"] != "2027-01-04" || row["late_added"] != 1.0 {
		t.Errorf("stability = %v", row)
	}
	if _, body := getReport(t, h, "/reports/freshness"); body["last_event_at"] != "2027-01-20T11:59:30Z" || body["lag_seconds"] != 30.0 {
		t.Errorf("freshness = %v", body)
	}
}

func TestTheSummaryAnswersTheOvertimeShareOfTheSiteAndHowManySitesItCovers(t *testing.T) {
	_, body := getReport(t, seededReports(t), "/reports/summary?"+window)
	o := body["overtime"].(map[string]any)
	want := map[string]any{"available": true, "sites_included": 1.0, "reason": nil, "missing_field": nil, "scheduled_heads": 2.0,
		"scheduled_minutes": 960.0, "overtime_minutes": 120.0, "heads_without_threshold": 0.0, "overtime_share": 0.125}
	if !reflect.DeepEqual(o, want) {
		t.Errorf("overtime = %v, want %v", o, want)
	}
	if body["as_of"] != "2027-01-20T12:00:00Z" || body["site"] != "WH1" {
		t.Errorf("summary = %v", body)
	}
	if cov := body["coverage"].(map[string]any); cov["coverage"] != 0.8 || cov["gap_alerts"] != 1.0 {
		t.Errorf("coverage totals = %v", cov)
	}
}

// A site that defines no regular shift is not available, for that site only: the answer names the reason and the field, and
// never a figure; another site of the same service is available.
func TestASiteWithoutARegularShiftIsNotAvailableAndNamesTheFieldItNeeds(t *testing.T) {
	_, body := getReport(t, seededReports(t), "/reports/summary?site=WH2&from=2027-01-01&to=2027-01-31")
	o := body["overtime"].(map[string]any)
	if o["available"] != false || o["reason"] != "no-regular-threshold" || o["missing_field"] == nil || o["sites_included"] != 0.0 || o["overtime_share"] != nil || o["scheduled_minutes"] != 0.0 {
		t.Errorf("overtime = %v", o)
	}
}

func TestTheOvertimeReportsAnswerTheDayAndTheWeekAsAggregates(t *testing.T) {
	h := seededReports(t)
	day := firstRow(t, h, "/reports/overtime/days")
	wantDay := map[string]any{"shift_date": "2027-01-04", "scheduled_heads": 2.0, "scheduled_minutes": 960.0, "overtime_minutes": 120.0, "heads_without_threshold": 0.0, "overtime_share": 0.125}
	if !reflect.DeepEqual(day, wantDay) {
		t.Errorf("day = %v, want %v", day, wantDay)
	}
	week := firstRow(t, h, "/reports/overtime/weeks")
	wantWeek := map[string]any{"week_start": "2027-01-04", "scheduled_heads": 2.0, "scheduled_minutes": 960.0, "overtime_minutes": 120.0, "heads_without_threshold": 0.0, "overtime_share": 0.125}
	if !reflect.DeepEqual(week, wantWeek) {
		t.Errorf("week = %v, want %v", week, wantWeek)
	}
}

func TestAnEmptyWindowAnswersAnEmptyListAndAFreshProjectionAnswersNulls(t *testing.T) {
	h := inboundhttp.NewReportsRouter(&inboundhttp.ReportsServer{Reports: &usecases.KPIReports{Reader: memory.NewKPIStore(), Clock: memory.NewFixedClock(reportsNow)}})
	rec, _ := getReport(t, h, "/reports/coverage?"+window)
	if rec.Body.String() != "{\"items\":[]}\n" && rec.Body.String() != "{\"items\":[]}" {
		t.Errorf("an empty window = %q, want {\"items\":[]}", rec.Body.String())
	}
	if _, body := getReport(t, h, "/reports/freshness"); body["last_event_at"] != nil || body["lag_seconds"] != nil {
		t.Errorf("freshness of an empty projection = %v", body)
	}
}

func TestAReportRefusesWhatTheEdgeAndTheDomainRefuse(t *testing.T) {
	h := seededReports(t)
	for target, want := range map[string]struct {
		status int
		slug   string
	}{
		"/reports/coverage":                                                  {400, "invalid-query-parameter"},
		"/reports/coverage?site=WH1&from=2027-01-01":                         {400, "invalid-query-parameter"},
		"/reports/coverage?site=%20WH1&from=2027-01-01&to=2027-01-31":        {400, "invalid-query-parameter"},
		"/reports/coverage?site=WH1&from=2027-1-1&to=2027-01-31":             {400, "invalid-query-parameter"},
		"/reports/coverage?site=WH1&from=2027-01-01&to=2027-01-31&limit=0":   {400, "invalid-list-query"},
		"/reports/coverage?site=WH1&from=2027-01-01&to=2027-01-31&limit=501": {400, "invalid-list-query"},
		"/reports/coverage?site=WH1&from=2027-01-01&to=2027-01-31&limit=x":   {400, "invalid-query-parameter"},
		"/reports/coverage?" + window + "&cursor=garbage":                    {400, "invalid-list-query"},
		"/reports/coverage?" + window + "&associate_id=EMP-1":                {400, "unknown-query-parameter"},
		"/reports/coverage?" + window + "&site=WH2":                          {400, "invalid-query-parameter"},
		"/reports/summary?" + window + "&limit=5":                            {400, "unknown-query-parameter"},
		"/reports/freshness?site=WH1":                                        {400, "unknown-query-parameter"},
		"/reports/coverage?site=WH1&from=2027-02-01&to=2027-01-01":           {422, "invalid-range"},
		"/reports/coverage?site=WH1&from=2027-01-01&to=2028-01-02":           {422, "invalid-range"},
		"/reports/coverage?site=WH1&from=2027-02-30&to=2027-03-01":           {400, "invalid-query-parameter"},
		"/reports/nope": {404, "not-found"},
	} {
		rec, body := getReport(t, h, target)
		typ, _ := body["type"].(string)
		if rec.Code != want.status || !strings.HasSuffix(typ, "/"+want.slug) || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
			t.Errorf("%s = %d %v, want %d %s", target, rec.Code, body, want.status, want.slug)
		}
	}
}

func TestEveryWriteVerbIsRefusedOnTheReportsRouter(t *testing.T) {
	h := seededReports(t)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "/reports/coverage?"+window, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s = %d, want 405", m, rec.Code)
		}
	}
}

// A page is the rows after the cursor, the pages add up to the list, and the last one carries no cursor.
func TestThePagesOfAReportAddUpToItsList(t *testing.T) {
	store := memory.NewKPIStore()
	apply := usecases.ProjectKPI{Store: store}
	for d := 1; d <= 7; d++ {
		id := shared.ScheduledShiftId(fmt.Sprintf("0194f3c2-7b1a-7c3e-8a5d-12345678900%d", d))
		for i, f := range []kpi.Fact{
			kpi.ShiftFact{Shift: id, Site: "WH1", Date: shared.LocalDate{Year: 2027, Month: 1, Day: d}, Code: "DAY", Version: 1},
			kpi.CoverageFact{Site: "WH1", Shift: id, Path: "PICK", Required: 3, Published: 2, Version: 1},
		} {
			if _, err := apply.Execute(context.Background(), repository.KPIEvent{ID: fmt.Sprintf("e%d-%d", d, i), Type: "t", Time: reportsNow}, f); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := inboundhttp.NewReportsRouter(&inboundhttp.ReportsServer{Reports: &usecases.KPIReports{Reader: store, Clock: memory.NewFixedClock(reportsNow)}})
	var dates []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 7 {
			t.Fatal("the cursor never ends")
		}
		target := "/reports/coverage?" + window + "&limit=3"
		if cursor != "" {
			target += "&cursor=" + cursor
		}
		_, body := getReport(t, h, target)
		for _, it := range body["items"].([]any) {
			dates = append(dates, it.(map[string]any)["shift_date"].(string))
		}
		if cursor, _ = body["nextCursor"].(string); cursor == "" {
			break
		}
	}
	if !sort.StringsAreSorted(dates) || len(dates) != 7 || dates[0] != "2027-01-01" || dates[6] != "2027-01-07" {
		t.Errorf("pages = %v, want the 7 days once each, in order", dates)
	}
}

// The router serves exactly the operations of apis/openapi-reports.yaml, under the same ids.
func TestReportsRoutesAndSpecAgree(t *testing.T) {
	spec := loadReportsSpec(t)
	got := map[string]string{}
	for path, item := range spec.Paths {
		for method, op := range item {
			got[strings.ToUpper(method)+" "+path] = op.OperationID
		}
	}
	code := map[string]string{}
	for _, op := range inboundhttp.ReportOperations() {
		code[op.Method+" "+op.Pattern] = op.ID
	}
	if keys(got) != keys(code) {
		t.Fatalf("spec and router disagree:\nspec:   %s\nrouter: %s", keys(got), keys(code))
	}
	for k, id := range got {
		if id == "" || code[k] != id {
			t.Errorf("%s: spec operationId %q, router %q", k, id, code[k])
		}
	}
}

func loadReportsSpec(t *testing.T) specDoc {
	t.Helper()
	raw, err := os.ReadFile("../../../../apis/openapi-reports.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var d specDoc
	if err := yaml.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Decision 6a: no property of any report, in the spec or in the answer, names an associate, a ranking or a score.
var bannedReportName = regexp.MustCompile(`(?i)associate|employee|worker|person|rank|score|rating|performance|productiv|leaderboard|top_|worst|best`)

func TestNoReportBodyOrSpecPropertyNamesAnAssociate(t *testing.T) {
	raw, err := os.ReadFile("../../../../apis/openapi-reports.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, hit := range namesIn("", doc, true) {
		t.Errorf("the reports spec names %s", hit)
	}
	h := seededReports(t)
	for _, target := range []string{"/reports/coverage?" + window, "/reports/stability?" + window, "/reports/adherence?" + window, "/reports/flex?" + window, "/reports/summary?" + window} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		var body any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		for _, hit := range namesIn("", body, false) {
			t.Errorf("%s answers %s", target, hit)
		}
		for _, id := range []string{"EMP-1", "EMP-2"} {
			if strings.Contains(rec.Body.String(), id) {
				t.Errorf("%s answers the associate id %s", target, id)
			}
		}
	}
}

// namesIn returns every key of a decoded document that names a person, a ranking or a score; in a spec, only the keys under a
// `properties`, a `schemas`, a `parameters` or the paths count, not its prose.
func namesIn(path string, v any, spec bool) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if namesPosition(path, spec) && bannedReportName.MatchString(k) {
				out = append(out, k+" at "+path)
			}
			if str, ok := c.(string); ok && spec && (k == "name" || k == "operationId") && bannedReportName.MatchString(str) {
				out = append(out, k+"="+str+" at "+path)
			}
			out = append(out, namesIn(path+"."+k, c, spec)...)
		}
	case []any:
		for _, c := range x {
			out = append(out, namesIn(path, c, spec)...)
		}
	}
	return out
}

// namesPosition says whether the keys under path are names (every key of an answer; in a spec, a schema, a property or a path).
func namesPosition(path string, spec bool) bool {
	return !spec || path == "components.schemas" || strings.HasSuffix(path, ".properties") || strings.HasPrefix(path, ".paths") && strings.Count(path, ".") == 1
}

// failingReader answers every read with one error.
type failingReader struct{ err error }

func (f failingReader) Coverage(context.Context, repository.KPIFilter) ([]kpi.CoverageRow, error) {
	return nil, f.err
}
func (f failingReader) Stability(context.Context, repository.KPIFilter) ([]kpi.StabilityRow, error) {
	return nil, f.err
}
func (f failingReader) Adherence(context.Context, repository.KPIFilter) ([]kpi.AdherenceRow, error) {
	return nil, f.err
}
func (f failingReader) Flex(context.Context, repository.KPIFilter) ([]kpi.FlexRow, error) {
	return nil, f.err
}
func (f failingReader) OvertimeDays(context.Context, repository.KPIFilter) ([]kpi.OvertimeRow, error) {
	return nil, f.err
}
func (f failingReader) OvertimeWeeks(context.Context, repository.KPIFilter) ([]kpi.OvertimeRow, error) {
	return nil, f.err
}
func (f failingReader) Summary(context.Context, repository.KPIFilter) (kpi.Summary, error) {
	return kpi.Summary{}, f.err
}
func (f failingReader) LastEvent(context.Context) (time.Time, bool, error) {
	return time.Time{}, false, f.err
}

// A transient refusal of the database (a statement that waited out its timeout, a serialization failure) is a 503 with
// Retry-After on every report; any other failure is a 500 whose detail never echoes the cause.
func TestATransientRefusalOfTheDatabaseIsA503WithRetryAfter(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		status int
	}{
		"a statement timeout":     {&pgconn.PgError{Code: "57014", Message: "secret-detail"}, 503},
		"a serialization failure": {&pgconn.PgError{Code: "40001"}, 503},
		"an unexpected failure":   {&pgconn.PgError{Code: "XX000", Message: "secret-detail"}, 500},
	} {
		h := inboundhttp.NewReportsRouter(&inboundhttp.ReportsServer{Reports: &usecases.KPIReports{Reader: failingReader{c.err}, Clock: memory.NewFixedClock(reportsNow)}})
		for _, path := range []string{"coverage", "stability", "adherence", "flex", "overtime/days", "overtime/weeks", "summary"} {
			rec, body := getReport(t, h, "/reports/"+path+"?"+window)
			if rec.Code != c.status || (c.status == 503) != (rec.Header().Get("Retry-After") != "") || strings.Contains(rec.Body.String(), "secret-detail") || body["type"] == nil {
				t.Errorf("%s, %s = %d %v (Retry-After %q)", name, path, rec.Code, body, rec.Header().Get("Retry-After"))
			}
		}
		if rec, _ := getReport(t, h, "/reports/freshness"); rec.Code != c.status {
			t.Errorf("%s, freshness = %d, want %d", name, rec.Code, c.status)
		}
	}
}
