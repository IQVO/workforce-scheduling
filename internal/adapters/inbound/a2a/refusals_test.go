package a2a_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
)

// A refusal is ANSWERED in the message, as a problem of the REST vocabulary, never raised as a JSON-RPC failure: the wire
// helpers fail on a transport error, so every case below also proves that.

func TestUnknownSkillIsAnsweredInBandWhateverItIsCalled(t *testing.T) {
	w := newWire(t, newHarness(t).seed().deps())
	for _, skill := range []string{
		"publish_work_schedule", "assign_associate", "approve_time_off", "accept_flex_offer", "propose_schedule", "COVERAGE_STATUS", "coverage-status", "x",
	} {
		t.Run(skill, func(t *testing.T) {
			got := w.skill(t, skill, map[string]any{"site": "WH1"})
			got.wantProblem(t, 400, "unknown-skill")
			if strings.Contains(got.Problem.Detail, "published") {
				t.Fatalf("the refusal promised something: %q", got.Problem.Detail)
			}
		})
	}
}

func TestMalformedSkillRequestsAreAnsweredInBand(t *testing.T) {
	w := newWire(t, newHarness(t).seed().deps())
	for name, c := range map[string]struct {
		part *a2a.Part
		slug string
	}{
		"plain text":                 {a2a.NewTextPart("what is the coverage?"), "malformed-skill-request"},
		"text that is not an object": {a2a.NewTextPart(`["coverage_status"]`), "malformed-skill-request"},
		"no skill field":             {a2a.NewDataPart(map[string]any{"arguments": map[string]any{"site": "WH1"}}), "malformed-skill-request"},
		"an empty skill":             {a2a.NewDataPart(map[string]any{"skill": "", "arguments": map[string]any{}}), "malformed-skill-request"},
		"an unknown top-level key":   {a2a.NewDataPart(map[string]any{"skill": "coverage_status", "arguments": map[string]any{"site": "WH1"}, "initiated_by": "x"}), "malformed-skill-request"},
		"trailing data":              {a2a.NewTextPart(`{"skill":"coverage_status","arguments":{"site":"WH1"}} {}`), "malformed-skill-request"},
		"a url part":                 {a2a.NewFileURLPart("https://example.com/x", "text/plain"), "malformed-skill-request"},
		"arguments as a string":      {a2a.NewDataPart(map[string]any{"skill": "coverage_status", "arguments": "WH1"}), "invalid-argument"},
		"arguments as a list":        {a2a.NewDataPart(map[string]any{"skill": "attendance_status", "arguments": []any{"WH1"}}), "invalid-argument"},
	} {
		t.Run(name, func(t *testing.T) { w.call(t, c.part).wantProblem(t, 400, c.slug) })
	}
}

// A message with no part at all is refused by the SDK before the executor, as invalid params of the protocol; the executor's own
// guard for it is pinned in parse_test.go.
func TestAMessageWithNoPartsIsRefusedByTheProtocolLayer(t *testing.T) {
	srv := httptest.NewServer(inbounda2a.Handler(inbounda2a.NewExecutor(newHarness(t).deps())))
	t.Cleanup(srv.Close)
	body := `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[]}}}`
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", "1.0")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(raw), `"code":-32602`) {
		t.Fatalf("reply = %d %s, want the protocol's invalid params", res.StatusCode, raw)
	}
}

func TestUnknownAndMisspelledArgumentsAreRefusedNeverIgnored(t *testing.T) {
	w := newWire(t, newHarness(t).seed().roster().deps())
	for skill, args := range map[string]map[string]any{
		"coverage_status":   {"site": "WH1", "pathid": "PICK", "gap": "closed"},
		"attendance_status": {"site": "WH1", "associate_id": "EMP-1042"},
	} {
		w.skill(t, skill, args).wantProblem(t, 400, "invalid-argument")
	}
	// Go's decoder matches names case-insensitively: a case variant of a real name still reaches it.
	got := w.skill(t, "coverage_status", map[string]any{"SITE": "WH1", "PathId": "PICK"})
	if got.Problem != nil {
		t.Fatalf("a case variant of a real argument was refused: %+v", got.Problem)
	}
}

func TestRequiredArgumentsAreRequired(t *testing.T) {
	w := newWire(t, newHarness(t).seed().deps())
	for name, c := range map[string]struct {
		skill string
		args  map[string]any
	}{
		"coverage without a site":           {"coverage_status", map[string]any{}},
		"coverage with a blank site":        {"coverage_status", map[string]any{"site": "  "}},
		"coverage with from alone":          {"coverage_status", map[string]any{"site": "WH1", "from": periodFrom}},
		"coverage with to alone":            {"coverage_status", map[string]any{"site": "WH1", "to": periodTo}},
		"attendance without a site":         {"attendance_status", map[string]any{}},
		"attendance with a blank site":      {"attendance_status", map[string]any{"site": ""}},
		"an offer id beside other filters":  {"coverage_status", map[string]any{"flexOfferId": "0194f3c2-7b1a-7c3e-8a5d-000000000001", "site": "WH1"}},
		"a request id beside other filters": {"attendance_status", map[string]any{"timeOffId": "0194f3c2-7b1a-7c3e-8a5d-000000000001", "associateId": "EMP-1"}},
		"a blank offer id":                  {"coverage_status", map[string]any{"flexOfferId": " "}},
	} {
		t.Run(name, func(t *testing.T) { w.skill(t, c.skill, c.args).wantProblem(t, 400, "invalid-argument") })
	}
}

func TestOverLimitInputIsRefused(t *testing.T) {
	w := newWire(t, newHarness(t).seed().roster().deps())
	for name, limit := range map[string]int{"zero": 0, "negative": -1, "one over the cap": 51, "far over the cap": 100000} {
		for _, skill := range []string{"coverage_status", "attendance_status"} {
			t.Run(skill+" "+name, func(t *testing.T) {
				w.skill(t, skill, map[string]any{"site": "WH1", "limit": limit}).wantProblem(t, 400, "invalid-list-query")
			})
		}
	}
	for _, edge := range []int{1, 50} {
		if got := w.skill(t, "coverage_status", map[string]any{"site": "WH1", "limit": edge}); got.Problem != nil {
			t.Fatalf("limit %d is inside the range: %+v", edge, got.Problem)
		}
	}
	t.Run("an identifier longer than the identifiers of the context", func(t *testing.T) {
		w.skill(t, "coverage_status", map[string]any{"site": strings.Repeat("W", 65)}).wantProblem(t, 422, "invalid-site-code")
	})
	t.Run("an argument longer than any identifier", func(t *testing.T) {
		w.skill(t, "coverage_status", map[string]any{"site": strings.Repeat("W", 129)}).wantProblem(t, 400, "invalid-argument")
		w.skill(t, "attendance_status", map[string]any{"site": "WH1", "associateId": strings.Repeat("E", 129)}).wantProblem(t, 400, "invalid-argument")
	})
	t.Run("a request larger than any legitimate one", func(t *testing.T) {
		big := a2a.NewTextPart(`{"skill":"coverage_status","arguments":{"site":"WH1","pathId":"` + strings.Repeat("P", 9<<10) + `"}}`)
		w.call(t, big).wantProblem(t, 413, "payload-too-large")
	})
}
