package http_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// The site is validated at the edge with the domain rule, before any use case: 1..64 bytes of valid
// UTF-8, no control character, no surrounding whitespace.
func TestSiteEdgeValidationTable(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		path string // the escaped path segment
		ok   bool
	}{
		"plain":              {"WH1", true},
		"unicode":            {url.PathEscape("Lisboa-Sé"), true},
		"64 bytes":           {strings.Repeat("a", 64), true},
		"65 bytes":           {strings.Repeat("a", 65), false},
		"multi-byte over 64": {url.PathEscape(strings.Repeat("é", 33)), false},
		"newline":            {"WH%0A1", false},
		"tab":                {"WH%091", false},
		"DEL":                {"WH%7F1", false},
		"C1 control":         {"WH%C2%851", false},
		"invalid UTF-8":      {"WH%FF1", false},
		"leading space":      {"%20WH1", false},
		"trailing space":     {"WH1%20", false},
		"only space":         {"%20", false},
	} {
		t.Run(name, func(t *testing.T) {
			f.t = t
			for _, target := range []string{"/sites/" + tc.path + "/shift-patterns", "/sites/" + tc.path + "/scheduled-shifts", "/sites/" + tc.path + "/shift-patterns/DAY"} {
				assertSite(t, tc.ok, f.get(target), "GET "+target)
			}
			assertSite(t, tc.ok, f.post("/sites/"+tc.path+"/shift-patterns", `{}`), "POST /sites/"+tc.path+"/shift-patterns")
		})
	}
}

// assertSite checks an answer is a refusal of the site (400 invalid-path-parameter) when the site is
// invalid, and anything but that refusal when it is valid.
func assertSite(t *testing.T, ok bool, a answer, what string) {
	t.Helper()
	refused := a.status == 400 && strings.HasSuffix(string(a.body), "\"instance\":\""+instanceOf(a)+"\"}\n") && strings.Contains(string(a.body), "/invalid-path-parameter\"")
	if ok && refused {
		t.Errorf("%s was refused: %s", what, a.body)
	}
	if !ok && !refused {
		t.Errorf("%s = %d %s, want 400 invalid-path-parameter", what, a.status, a.body)
	}
}

func instanceOf(a answer) string {
	var m map[string]any
	_ = json.Unmarshal(a.body, &m)
	s, _ := m["instance"].(string)
	return s
}

func TestNULAnywhereIsAClientErrorBeforeTheKeyIsRecorded(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		target, body string
		status       int
		slug         string
	}{
		"NUL in the path":        {"/sites/WH%001/shift-patterns", dayPattern, 404, "not-found"},
		"NUL escape in the body": {"/sites/WH1/shift-patterns", strings.Replace(dayPattern, "Day", `D\u0000y`, 1), 400, "malformed-request-body"},
		"raw NUL in the body":    {"/sites/WH1/shift-patterns", strings.Replace(dayPattern, "Day", "D\x00y", 1), 400, "malformed-request-body"},
		"NUL in the query":       {"/sites/WH1/shift-patterns?include_retired=%00", "", 400, "malformed-request-body"},
	} {
		a := f.withKey("POST", tc.target, tc.body, "nul-"+name)
		if tc.body == "" {
			a = f.get(tc.target)
		}
		if a.status != tc.status || a.slug(t) != tc.slug {
			t.Errorf("%s = %d %s", name, a.status, a.body)
		}
	}
	if a := f.withKey("POST", "/sites/WH1/shift-patterns", dayPattern, "nul-NUL escape in the body"); a.header.Get("Idempotency-Replayed") != "" || a.status != 201 {
		t.Fatalf("a request rejected for a NUL recorded its key: %d %v", a.status, a.header)
	}
	if a := f.withKey("POST", "/sites/WH1/shift-patterns", strings.Replace(dayPattern, "DAY", "NITE", 1), "nul-raw NUL in the body"); a.header.Get("Idempotency-Replayed") != "" || a.status != 201 {
		t.Fatalf("a request rejected for a raw NUL recorded its key: %d %v", a.status, a.header)
	}
}

func TestBadPercentEncodingInTheQueryIsRefused(t *testing.T) {
	f := newFixture(t)
	if a := f.get("/sites/WH1/scheduled-shifts?from=%zz"); a.status != 400 || a.slug(t) != "invalid-query-parameter" {
		t.Fatalf("= %d %s", a.status, a.body)
	}
}

// A body is bounded: a document over the limit is refused, never read whole.
// changed because: an over-limit body is 413 payload-too-large now, no longer a 400 syntax error of
// the truncated read.
func TestAnOversizedBodyIsRefused(t *testing.T) {
	f := newFixture(t)
	big := `{"code":"X","name":"` + strings.Repeat("n", 70<<10) + `"}`
	if a := f.post("/sites/WH1/shift-patterns", big); a.status != 413 || a.slug(t) != "payload-too-large" {
		t.Fatalf("= %d %.120s", a.status, a.body)
	}
}

func TestTrailingDataAfterTheBodyIsRefused(t *testing.T) {
	f := newFixture(t)
	if a := f.post("/sites/WH1/shift-patterns", dayPattern+` {}`); a.status != 400 || a.slug(t) != "malformed-request-body" {
		t.Fatalf("= %d %s", a.status, a.body)
	}
}
