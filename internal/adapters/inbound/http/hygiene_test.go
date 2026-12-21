package http_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// jsonOfSize is a JSON object of exactly n bytes (an unknown field, so a body that is read and
// parsed is a 400, never a success).
func jsonOfSize(n int) string {
	const frame = `{"pad":""}`
	return `{"pad":"` + strings.Repeat("a", n-len(frame)) + `"}`
}

const bodyLimit = 64 << 10

func TestABodyOverTheLimitIs413AndOneAtTheLimitIsRead(t *testing.T) {
	f := newFixture(t)
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		target := "/sites/WH1/shift-patterns"
		if method == http.MethodPut {
			target += "/DAY"
		}
		send := func(body string) answer {
			return f.do(method, target, body, "Idempotency-Key", "size-"+method+itoa(len(body)))
		}
		if a := send(jsonOfSize(bodyLimit)); a.status != 400 || a.slug(t) != "malformed-request-body" {
			t.Errorf("%s of exactly the limit = %d %.120s, want it read (400 malformed-request-body)", method, a.status, a.body)
		}
		if a := send(jsonOfSize(bodyLimit + 1)); a.status != 413 || a.slug(t) != "payload-too-large" {
			t.Errorf("%s one byte over the limit = %d %.120s, want 413 payload-too-large", method, a.status, a.body)
		}
		if a := send(jsonOfSize(5 * bodyLimit)); a.status != 413 {
			t.Errorf("%s of five times the limit = %d, want 413", method, a.status)
		}
	}
}

// A body of unknown length (chunked) is bounded by what is read, not by a header.
func TestAChunkedBodyIsBoundedByWhatIsRead(t *testing.T) {
	f := newFixture(t)
	send := func(n int) answer {
		req := httptest.NewRequest(http.MethodPost, "/sites/WH1/shift-patterns", strings.NewReader(jsonOfSize(n)))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "chunked-"+itoa(n))
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		return answer{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
	}
	if a := send(bodyLimit); a.status != 400 {
		t.Errorf("a chunked body of exactly the limit = %d %.100s, want it read (400)", a.status, a.body)
	}
	if a := send(bodyLimit + 1); a.status != 413 {
		t.Errorf("a chunked body one byte over = %d %.100s, want 413", a.status, a.body)
	}
}

// A body that declares its length over the limit is refused without being read.
func TestADeclaredLengthOverTheLimitIs413(t *testing.T) {
	f := newFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/sites/WH1/shift-patterns", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "declared")
	req.ContentLength = 1 << 30
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Fatalf("= %d %s", rec.Code, rec.Body)
	}
}

// A refused body is not an answer to remember: the same key with a good body executes.
func TestARefusedBodyDoesNotRecordItsKey(t *testing.T) {
	f := newFixture(t)
	if a := f.withKey("POST", "/sites/WH1/shift-patterns", jsonOfSize(bodyLimit+1), "k413"); a.status != 413 {
		t.Fatalf("oversized = %d", a.status)
	}
	if a := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "k413"); a.status != 201 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry of an oversized body under its key = %d replayed=%q %s", a.status, a.header.Get("Idempotency-Replayed"), a.body)
	}
	if a := f.do("POST", "/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2026-12-22"}`, "Idempotency-Key", "k415", "Content-Type", "text/plain"); a.status != 415 {
		t.Fatalf("text/plain = %d", a.status)
	}
	if a := f.withKey("POST", "/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2026-12-21","to":"2026-12-22"}`, "k415"); a.status != 201 || a.header.Get("Idempotency-Replayed") != "" {
		t.Fatalf("the retry of a refused media type under its key = %d replayed=%q %s", a.status, a.header.Get("Idempotency-Replayed"), a.body)
	}
}

func TestOnlyJSONBodiesAreAcceptedOnPostAndPut(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	for ct, want := range map[string]int{
		"text/plain": 415, "application/x-www-form-urlencoded": 415, "application/problem+json": 415, "application/jsonx": 415,
		"application/json; charset=latin1": 415, ";;": 415, noContentType: 415,
		"application/json": 201, "application/json; charset=utf-8": 201, "Application/JSON": 201, "application/json;charset=UTF-8": 201,
	} {
		a := f.do("POST", "/sites/WH1/shift-patterns/DAY/schedulings", `{"from":"2027-01-04","to":"2027-01-04"}`, "Idempotency-Key", "ct-"+ct, "Content-Type", ct)
		if a.status != want {
			t.Errorf("Content-Type %q = %d %.100s, want %d", ct, a.status, a.body, want)
		}
		if want == 415 && a.slug(t) != "unsupported-media-type" {
			t.Errorf("Content-Type %q slug = %s", ct, a.slug(t))
		}
	}
	put := f.do("PUT", "/sites/WH1/shift-patterns/DAY", `{}`, "Idempotency-Key", "put-ct", "Content-Type", "text/plain")
	if put.status != 415 {
		t.Errorf("PUT text/plain = %d", put.status)
	}
}

// A command with no body takes no Content-Type.
func TestARequestWithoutABodyNeedsNoContentType(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	if a := f.do("POST", "/sites/WH1/shift-patterns/DAY/retirements", "", "Idempotency-Key", "retire", "Content-Type", "text/plain"); a.status != 200 {
		t.Fatalf("retire without a body = %d %s", a.status, a.body)
	}
}

// Every answer of the API, problems, probes, replays and a recovered panic included, forbids
// sniffing and caching.
func TestEveryAnswerForbidsSniffingAndCaching(t *testing.T) {
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) {
		s.Metrics = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("# ok\n")) })
	})
	f.definePattern()
	f.withKey("POST", "/sites/WH1/shift-patterns/DAY/retirements", "", "again")
	cases := map[string]answer{
		"healthz":   f.get("/healthz"),
		"readyz":    f.get("/readyz"),
		"metrics":   f.get("/metrics"),
		"list":      f.get("/sites/WH1/shift-patterns"),
		"created":   f.post("/sites/WH1/shift-patterns", strings.Replace(dayPattern, `"DAY"`, `"NITE"`, 1)),
		"replay":    f.withKey("POST", "/sites/WH1/shift-patterns/DAY/retirements", "", "again"),
		"404":       f.get("/nowhere"),
		"405":       f.do("DELETE", "/scheduled-shifts/0194f3c2-7b1a-7c3e-8a5d-000000000fff", ""),
		"400 query": f.get("/sites/WH1/scheduled-shifts?limit=x"),
		"413":       f.withKey("POST", "/sites/WH1/shift-patterns", jsonOfSize(bodyLimit+1), "big"),
		"415":       f.do("POST", "/sites/WH1/shift-patterns", "{}", "Idempotency-Key", "ct", "Content-Type", "text/plain"),
		"nul path":  f.get("/sites/WH%001/shift-patterns"),
	}
	for name, a := range cases {
		if got := a.header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s (%d): X-Content-Type-Options = %q", name, a.status, got)
		}
		if got := a.header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s (%d): Cache-Control = %q", name, a.status, got)
		}
	}
	if a := cases["replay"]; a.header.Get("Idempotency-Replayed") != "true" {
		t.Errorf("the replay case is not a replay: %v", a.header)
	}
}
