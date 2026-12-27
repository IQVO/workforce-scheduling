package http_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/availability"
	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/memory"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/adherence"
)

// t0 is "now" in the tests: Sunday 2026-12-20 at noon UTC.
var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// seen records every (method, route pattern, status) any test of the package made the router answer, for
// TestEveryStatusTheRouterAnsweredIsDeclaredForItsOperation.
var (
	seenMu sync.Mutex
	seen   = map[[3]string]bool{}
)

func recordStatus(method, route string, status int, _ time.Duration) {
	seenMu.Lock()
	defer seenMu.Unlock()
	seen[[3]string{method, route, strconv.Itoa(status)}] = true
}

type fixture struct {
	t     *testing.T
	store *memory.Store
	clock *memory.FixedClock
	srv   *inboundhttp.Server
	h     http.Handler
}

func newFixture(t *testing.T) *fixture { return newFixtureWith(t, nil) }

// newFixtureWith builds the router over the in-memory twin; adjust may swap a port or a field of
// the server.
func newFixtureWith(t *testing.T, adjust func(*usecases.Deps, *inboundhttp.Server)) *fixture {
	t.Helper()
	return newFixtureCfg(t, adherence.DefaultConfig(), adjust)
}

// newFixtureCfg is newFixtureWith with the configuration of the adherence chosen (the default one collects no facts).
func newFixtureCfg(t *testing.T, cfg adherence.Config, adjust func(*usecases.Deps, *inboundhttp.Server)) *fixture {
	t.Helper()
	s := memory.NewStore()
	clock := memory.NewFixedClock(t0)
	deps := usecases.Deps{Patterns: s.Patterns(), Shifts: s.Shifts(), Rules: s.RulePolicies(), UoW: s, Clock: clock, Ids: memory.NewSeqIds(), Events: s}
	srv := &inboundhttp.Server{Idempotency: s.Idempotency(), UoW: s, Now: clock.Now, Observe: recordStatus}
	if adjust != nil {
		adjust(&deps, srv)
	}
	closer := &usecases.FlexCloser{Offers: s.FlexOffers(), Events: s}
	deps.Flex = closer
	srv.Service = usecases.NewService(deps)
	srv.Profiles = usecases.NewProfileService(usecases.ProfileDeps{Profiles: s.Profiles(), UoW: deps.UoW, Clock: clock, Events: deps.Events})
	srv.Rules = usecases.NewRulesService(usecases.RulesDeps{Rules: s.RulePolicies(), UoW: deps.UoW, Clock: clock, Events: deps.Events})
	srv.Schedules = usecases.NewScheduleService(usecases.ScheduleDeps{
		Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(), Availability: availability.NoTimeOff{},
		UoW: deps.UoW, Clock: clock, Events: deps.Events, Coverage: s.Coverage(),
		Adherence: usecases.NewAdherenceProjector(s.Adherence(), s, cfg), Flex: closer,
	})
	srv.Flex = usecases.NewFlexService(usecases.FlexDeps{
		Offers: s.FlexOffers(), Roster: s.Roster(), Finder: s.FlexSchedules(), Schedules: srv.Schedules, Closer: closer, UoW: deps.UoW, Clock: clock, Ids: memory.NewSeqIds(),
	})
	srv.TimeOff = usecases.NewTimeOffService(usecases.TimeOffDeps{Requests: s.TimeOff(), Roster: s.Roster(), UoW: deps.UoW, Clock: clock, Ids: memory.NewSeqIds(), Events: deps.Events})
	srv.Coverage = usecases.NewCoverageService(s.CoverageReader())
	srv.Adherence = usecases.NewAdherenceService(s.AdherenceReader())
	srv.Proposals = usecases.NewProposalService(usecases.ProposalDeps{
		Snapshot: s, Reader: s.ProposalReader(), Schedules: s.Schedules(), Roster: s.Roster(), Profiles: s.Profiles(), Rules: s.RulePolicies(),
		Availability: availability.NoTimeOff{}, Strategy: usecases.GreedyStrategy{}, Clock: clock,
	})
	return &fixture{t: t, store: s, clock: clock, srv: srv, h: inboundhttp.NewRouter(srv)}
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(a.body, &m); err != nil {
		t.Fatalf("body is not a JSON object: %v: %s", err, a.body)
	}
	return m
}

// slug returns the problem slug of the answer, failing when it is not a problem+json document.
func (a answer) slug(t *testing.T) string {
	t.Helper()
	if ct := a.header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type = %q, want application/problem+json (status %d, body %s)", ct, a.status, a.body)
	}
	m := a.json(t)
	typ, _ := m["type"].(string)
	const base = "https://errors.workforce-scheduling.warehouse-systems.dev/"
	if !strings.HasPrefix(typ, base) {
		t.Fatalf("problem type = %q", typ)
	}
	if int(m["status"].(float64)) != a.status {
		t.Fatalf("problem status %v != HTTP status %d", m["status"], a.status)
	}
	return strings.TrimPrefix(typ, base)
}

func (f *fixture) do(method, target string, body string, headers ...string) answer {
	f.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = bytes.NewBufferString(body)
	}
	req := httptest.NewRequest(method, target, rd)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	if body != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if req.Header.Get("Content-Type") == noContentType {
		req.Header.Del("Content-Type")
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return answer{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
}

// noContentType, as the value of a Content-Type header pair, sends the request without one.
const noContentType = "<none>"

var keySeq int

// post sends a POST with a fresh Idempotency-Key.
func (f *fixture) post(target, body string) answer {
	f.t.Helper()
	keySeq++
	return f.do(http.MethodPost, target, body, "Idempotency-Key", "k-"+strings.Repeat("x", 3)+itoa(keySeq))
}

func (f *fixture) put(target, body string) answer {
	f.t.Helper()
	keySeq++
	return f.do(http.MethodPut, target, body, "Idempotency-Key", "p-"+itoa(keySeq))
}

func (f *fixture) get(target string) answer { f.t.Helper(); return f.do(http.MethodGet, target, "") }

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

const dayPattern = `{"code":"DAY","name":"Day","zone":"Europe/Lisbon","weekdays":["Monday","tuesday","WEDNESDAY","thursday","friday"],"start":"06:00","end":"14:00","breaks":[{"offset_minutes":240,"minutes":30,"paid":false}]}`

func (f *fixture) definePattern() {
	f.t.Helper()
	if a := f.post("/sites/WH1/shift-patterns", dayPattern); a.status != 201 {
		f.t.Fatalf("define: %d %s", a.status, a.body)
	}
}

// scheduleOne schedules the DAY occurrence of 2026-12-21 and returns the shift id.
func (f *fixture) scheduleOne(date string) string {
	f.t.Helper()
	a := f.post("/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"`+date+`"}`)
	if a.status != 201 {
		f.t.Fatalf("schedule: %d %s", a.status, a.body)
	}
	return a.json(f.t)["scheduled_shift_id"].(string)
}
