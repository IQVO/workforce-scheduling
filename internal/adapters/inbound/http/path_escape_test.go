package http_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A percent-escaped {site} means the same site however the escape is spelled: chi hands a handler
// the RAW path segment when the request carries a RawPath (lower-case hex, an escaped slash), so
// /sites/Caf%c3%a9 used to define the site "Caf%c3%a9" and /sites/a%7fb and /sites/a%0ab slipped
// the control-character rule as literal text.
func TestASiteIsTheSameWhateverTheCaseOfItsPercentEscapes(t *testing.T) {
	f := newFixture(t)
	upper := f.post("/sites/Caf%C3%A9/shift-patterns", dayPattern)
	if upper.status != 201 || upper.json(t)["site"] != "Café" {
		t.Fatalf("upper-case escape = %d %s", upper.status, upper.body)
	}
	if loc := upper.header.Get("Location"); loc != "/sites/Caf%C3%A9/shift-patterns/DAY" {
		t.Fatalf("Location = %q", loc)
	}
	for _, spelling := range []string{"Caf%c3%a9", "Caf%C3%A9", "Caf%c3%A9", "Caf%C3%a9", "Café"} {
		got := f.get("/sites/" + spelling + "/shift-patterns/DAY")
		if got.status != 200 || got.json(t)["site"] != "Café" {
			t.Errorf("spelling %q names another site: %d %s", spelling, got.status, got.body)
		}
	}
}

// An escaped slash is a character of the site, not a separator, in either case of its hex.
func TestAnEscapedSlashIsPartOfTheSite(t *testing.T) {
	f := newFixture(t)
	a := f.post("/sites/a%2Fb/shift-patterns", dayPattern)
	if a.status != 201 || a.json(t)["site"] != "a/b" || a.header.Get("Location") != "/sites/a%2Fb/shift-patterns/DAY" {
		t.Fatalf("define on a%%2Fb = %d %v %s", a.status, a.header, a.body)
	}
	for _, spelling := range []string{"a%2Fb", "a%2fb"} {
		if got := f.get("/sites/" + spelling + "/shift-patterns/DAY"); got.status != 200 || got.json(t)["site"] != "a/b" {
			t.Errorf("spelling %q = %d %s", spelling, got.status, got.body)
		}
	}
	if got := f.get("/sites/a%2Fb/scheduled-shifts"); got.status != 200 {
		t.Errorf("listing = %d %s", got.status, got.body)
	}
}

func TestAControlCharacterInASiteIsRefusedInEitherCaseOfItsEscape(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"/sites/a%7Fb/shift-patterns", "/sites/a%7fb/shift-patterns", "/sites/a%0Ab/shift-patterns", "/sites/a%0ab/shift-patterns", "/sites/a%1f/shift-patterns", "/sites/a%C2%85/shift-patterns", "/sites/a%c2%85/shift-patterns"} {
		a := f.get(p)
		if a.status != 400 || a.slug(t) != "invalid-path-parameter" {
			t.Errorf("GET %s = %d %s, want 400 invalid-path-parameter", p, a.status, a.body)
		}
		if w := f.post(p, dayPattern); w.status != 400 {
			t.Errorf("POST %s = %d, want 400", p, w.status)
		}
	}
}

// {code} and {id} are decoded too: an escaped letter is the letter.
func TestACodeAndAnIDAreDecodedLikeASite(t *testing.T) {
	f := newFixture(t)
	f.definePattern()
	id := f.scheduleOne("2026-12-21")
	if a := f.get("/sites/WH1/shift-patterns/%44AY"); a.status != 200 || a.json(t)["code"] != "DAY" {
		t.Errorf("code %%44AY = %d %s", a.status, a.body)
	}
	if a := f.get("/sites/WH1/shift-patterns/%64ay"); a.status != 404 {
		t.Errorf("code %%64ay (lower-case d is another code) = %d %s", a.status, a.body)
	}
	escapedID := "%30" + id[1:]
	if a := f.get("/scheduled-shifts/" + escapedID); a.status != 200 || a.json(t)["scheduled_shift_id"] != id {
		t.Errorf("id %s = %d %s", escapedID, a.status, a.body)
	}
	if a := f.get("/sites/WH1/shift-patterns/DAY%2F"); a.status != 400 || a.slug(t) != "invalid-path-parameter" {
		t.Errorf("code with an escaped slash = %d %s", a.status, a.body)
	}
}

// A segment that cannot be unescaped is refused as a bad path parameter (net/http answers such a
// request itself before the router; a handler reached by another way must still not take it raw).
func TestASegmentThatCannotBeUnescapedIsRefused(t *testing.T) {
	f := newFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/sites/WH1/shift-patterns", nil)
	req.URL.Path = "/sites/a%zz/shift-patterns"
	req.URL.RawPath = "/sites/a%zz/shift-patterns"
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("= %d %s", rec.Code, rec.Body)
	}
}
