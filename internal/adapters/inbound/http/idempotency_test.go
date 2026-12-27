package http_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/calendar"
)

func (f *fixture) withKey(method, target, body, key string) answer {
	f.t.Helper()
	return f.do(method, target, body, "Idempotency-Key", key)
}

func TestReplayIsByteIdenticalAndMarked(t *testing.T) {
	f := newFixture(t)
	first := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "define-1")
	second := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "define-1")
	if first.status != 201 || second.status != 201 || !bytes.Equal(first.body, second.body) {
		t.Fatalf("replay differs: %d %s / %d %s", first.status, first.body, second.status, second.body)
	}
	if first.header.Get("Idempotency-Replayed") != "" || second.header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replayed header: first %q second %q", first.header.Get("Idempotency-Replayed"), second.header.Get("Idempotency-Replayed"))
	}
	if second.header.Get("Location") != "/sites/WH1/shift-patterns/DAY" || second.header.Get("Content-Type") != "application/json" {
		t.Fatalf("replay headers = %v", second.header)
	}
	if got := f.get("/sites/WH1/shift-patterns").json(t)["items"].([]any); len(got) != 1 {
		t.Fatalf("a replay ran the command again: %d patterns", len(got))
	}
}

func TestReplayOfAShiftCreationMintsOneShift(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	a := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "shift-1")
	b := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "shift-1")
	if a.status != 201 || b.status != 201 || !bytes.Equal(a.body, b.body) {
		t.Fatalf("%d %s / %d %s", a.status, a.body, b.status, b.body)
	}
	if got := len(f.store.EventNames()); got != 1 {
		t.Fatalf("events after a replay = %d, want 1", got)
	}
}

func TestSameKeyWithAnotherRequestIsReused(t *testing.T) {
	f := newFixture(t)
	f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "k")
	for name, tc := range map[string]struct{ method, target, body string }{
		"another body":   {"POST", "/sites/WH1/shift-patterns", strings.Replace(dayPattern, `"Day"`, `"Other"`, 1)},
		"another path":   {"POST", "/sites/WH2/shift-patterns", dayPattern},
		"another method": {"PUT", "/sites/WH1/shift-patterns/DAY", dayPattern},
		"another query":  {"POST", "/sites/WH1/shift-patterns?x=1", dayPattern},
	} {
		a := f.withKey(tc.method, tc.target, tc.body, "k")
		if a.status != 409 || a.slug(t) != "idempotency-key-reused" {
			t.Fatalf("%s = %d %s", name, a.status, a.body)
		}
	}
}

func TestKeyIsRequiredOnEveryPostAndPutAndValidated(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	id := f.scheduleOne("2026-12-21")
	for _, op := range []struct{ method, target, body string }{
		{"POST", "/sites/WH1/shift-patterns", dayPattern},
		{"PUT", "/sites/WH1/shift-patterns/DAY", `{}`},
		{"POST", "/sites/WH1/shift-patterns/DAY/retirements", ``},
		{"POST", "/sites/WH1/shift-patterns/DAY/schedulings", `{}`},
		{"POST", "/sites/WH1/scheduled-shifts", `{}`},
		{"POST", "/scheduled-shifts/" + id + "/reschedules", `{}`},
		{"POST", "/scheduled-shifts/" + id + "/cancellations", `{}`},
	} {
		if a := f.do(op.method, op.target, op.body); a.status != 400 || a.slug(t) != "idempotency-key-required" {
			t.Fatalf("%s %s without a key = %d %s", op.method, op.target, a.status, a.body)
		}
	}
	for name, key := range map[string]string{"too long": strings.Repeat("k", 129), "control character": "a\tb", "non ASCII": "chave-é", "DEL": "a\x7fb", "unit separator": "a\x1fb"} {
		if a := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, key); a.status != 400 || a.slug(t) != "idempotency-key-invalid" {
			t.Fatalf("key %s = %d %s", name, a.status, a.body)
		}
	}
	for _, key := range []string{"k", strings.Repeat("k", 128), "a b~!"} {
		if !inboundhttp.ValidIdempotencyKey(key) {
			t.Errorf("key %q refused", key)
		}
	}
	if inboundhttp.ValidIdempotencyKey("") {
		t.Error("an empty key is valid")
	}
}

func TestAFinalRefusalIsStoredAndReplayed(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	a := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "again")
	b := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "again")
	if a.status != 409 || a.slug(t) != "pattern-already-defined" || b.status != 409 || !bytes.Equal(a.body, b.body) || b.header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("final refusal replay: %d %s / %d %s %v", a.status, a.body, b.status, b.body, b.header)
	}
}

func TestARetryableRefusalIsNotStoredSoTheKeyRetriesTheWork(t *testing.T) {
	f := newFixture(t)
	first := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "late")
	if first.status != 404 || first.slug(t) != "not-found" {
		t.Fatalf("first = %d %s", first.status, first.body)
	}
	f.definePattern()
	second := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "late")
	if second.status != 201 || second.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry under the released key = %d %s", second.status, second.body)
	}
	// A different body under a released key is a new request, not a reuse.
	other := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"GONE","date":"2026-12-21"}`, "released")
	again := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-22"}`, "released")
	if other.status != 404 || again.status != 201 {
		t.Fatalf("released key reuse = %d / %d %s", other.status, again.status, again.body)
	}
}

// failingEvents refuses the append, so the command fails after its row was saved.
type failingEvents struct{ err error }

func (e failingEvents) Append(context.Context, ...calendar.Event) error { return e.err }

func TestAServerErrorIsNeverStoredAndRollsTheCommandBack(t *testing.T) {
	boom := errors.New("disk on fire")
	f := newFixtureWith(t, func(d *usecases.Deps, _ *inboundhttp.Server) { d.Events = failingEvents{boom} })
	f.definePattern()
	a := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "five")
	b := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "five")
	for _, x := range []answer{a, b} {
		if x.status != 500 || x.slug(t) != "internal-error" || strings.Contains(string(x.body), "disk on fire") || x.header.Get("Idempotency-Replayed") != "" {
			t.Fatalf("5xx answer = %d %s", x.status, x.body)
		}
	}
	if got := f.get("/sites/WH1/scheduled-shifts").json(t)["items"].([]any); len(got) != 0 {
		t.Fatalf("a failed command left %d shifts", len(got))
	}
}

// pgError carries a SQLSTATE like a Postgres error does.
type pgError struct{ code string }

func (e pgError) Error() string    { return "pg " + e.code }
func (e pgError) SQLState() string { return e.code }

func TestTransientDatabaseErrorsAreARetryable503WithRetryAfter(t *testing.T) {
	for _, code := range []string{"40001", "57014"} {
		f := newFixtureWith(t, func(d *usecases.Deps, _ *inboundhttp.Server) {
			d.Events = failingEvents{errors.Join(errors.New("wrapped"), pgError{code})}
		})
		f.definePattern()
		a := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "t-"+code)
		if a.status != 503 || a.slug(t) != "temporarily-unavailable" || a.header.Get("Retry-After") != "1" {
			t.Fatalf("SQLSTATE %s = %d %v %s", code, a.status, a.header, a.body)
		}
		if f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "t-"+code).header.Get("Idempotency-Replayed") != "" {
			t.Fatalf("a 503 was stored for SQLSTATE %s", code)
		}
	}
	f := newFixtureWith(t, func(d *usecases.Deps, _ *inboundhttp.Server) { d.Events = failingEvents{pgError{"23505"}} })
	f.definePattern()
	if a := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "x"); a.status != 500 {
		t.Fatalf("another SQLSTATE = %d", a.status)
	}
}

func TestARouterWithoutAStoreRefusesToBuild(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("NewRouter built a router with no idempotency store")
		}
	}()
	inboundhttp.NewRouter(&inboundhttp.Server{})
}

func TestEveryCommandRouteIsWrappedByTheKeyMiddleware(t *testing.T) {
	want := []string{"definePattern", "redefinePattern", "retirePattern", "scheduleRange", "createShift", "rescheduleShift", "cancelShift",
		// changed because: the work profile commands are keyed routes too, and so is the PUT of the work rules.
		"setWorkRules",
		// changed because: the work schedule commands are keyed routes too.
		"openSchedule", "assignAssociate", "unassignAssociate", "publishSchedule",
		// changed because: the time off commands (request, approve, decline, cancel) are keyed routes too.
		"requestTimeOff", "approveTimeOff", "declineTimeOff", "cancelTimeOff",
		// changed because: the flex offer commands (open, accept, close) are keyed routes too.
		"openFlexOffer", "acceptFlexOffer", "closeFlexOffer",
		"registerProfile", "changeContract", "grantQualification", "revokeQualification"}
	got := inboundhttp.KeyedOperations()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("keyed operations = %v, want %v", got, want)
	}
	for _, op := range inboundhttp.Operations() {
		isWrite := op.Method == http.MethodPost || op.Method == http.MethodPut
		keyed := false
		for _, k := range got {
			keyed = keyed || k == op.ID
		}
		// changed because: the schedule proposal is a POST that reads and stores nothing (ADR 0020): a repeat is the same question
		// asked again, so it takes no key, and it is the one write verb that is not keyed.
		if op.ID == "proposeSchedule" {
			if keyed {
				t.Error("the schedule proposal is keyed: it stores nothing, a key would only be stored")
			}
			continue
		}
		if isWrite != keyed {
			t.Errorf("%s %s: write=%v keyed=%v", op.Method, op.Pattern, isWrite, keyed)
		}
	}
}

// The middleware is generic over the route: the same key and path under another method is a
// different request.
func TestTheFingerprintIncludesTheMethod(t *testing.T) {
	f := newFixture(t)
	h := inboundhttp.KeyMiddleware(f.store.Idempotency(), f.store, f.clock.Now)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	send := func(method string) int {
		req := httptest.NewRequest(method, "/anything", strings.NewReader("{}"))
		req.Header.Set("Idempotency-Key", "same-key")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if first, other := send(http.MethodPost), send(http.MethodPut); first != 201 || other != 409 {
		t.Fatalf("POST then PUT under one key = %d, %d; want 201, 409", first, other)
	}
}
