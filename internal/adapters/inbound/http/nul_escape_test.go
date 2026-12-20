package http_test

import (
	"strings"
	"testing"
)

// An escaped backslash does not hide the NUL escape that follows it: `\\` then `\u0000` is the text
// backslash and a NUL. Without the even-count rule it reached Postgres (22021 -> 500).
func TestANULEscapeAfterAnEscapedBackslashIsStillANUL(t *testing.T) {
	f := newFixture(t)
	body := strings.Replace(dayPattern, `"Day"`, `"a\\\u0000b"`, 1)
	a := f.post("/sites/WH1/shift-patterns", body)
	if a.status != 400 || a.slug(t) != "malformed-request-body" {
		t.Fatalf("name with an escaped backslash then \\u0000 = %d %s, want 400 malformed-request-body", a.status, a.body)
	}
	// And an escaped backslash followed by the plain text u0000 is not a NUL.
	ok := f.post("/sites/WH1/shift-patterns", strings.Replace(dayPattern, `"Day"`, `"a\\u0000b"`, 1))
	if ok.status != 201 {
		t.Fatalf("name with a backslash and the text u0000 = %d %s, want 201", ok.status, ok.body)
	}
}
