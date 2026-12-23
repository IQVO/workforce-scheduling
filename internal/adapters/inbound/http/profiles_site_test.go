package http_test

import (
	"net/http"
	"testing"
)

// The site of a contract change is taken as written: surrounding whitespace is refused, not trimmed.
func TestTheSiteOfAContractChangeIsTakenAsWritten(t *testing.T) {
	f := newFixture(t)
	f.mustRegister("EMP-1042")
	for _, site := range []string{" WH2", "WH2 ", "\\u00a0WH2"} {
		a := f.do(http.MethodPut, "/work-profiles/EMP-1042/contract", `{"home_site":"`+site+`","employment":"EMPLOYEE","contracted_weekly_minutes":1200}`,
			"Idempotency-Key", "k"+site, "Content-Type", "application/json")
		if a.status != 422 || a.slug(t) != "invalid-site-code" {
			t.Errorf("contract site %q = %d %s, want 422 invalid-site-code", site, a.status, a.body)
		}
	}
	if got := f.get("/work-profiles/EMP-1042").json(t)["home_site"]; got != "WH1" {
		t.Errorf("home_site = %v, want WH1 untouched", got)
	}
}

// The site of a registration is taken as written too.
func TestTheSiteOfARegistrationIsTakenAsWritten(t *testing.T) {
	f := newFixture(t)
	for _, site := range []string{" WH1", "WH1 "} {
		a := f.do(http.MethodPost, "/work-profiles", `{"associate_id":"S-1","home_site":"`+site+`","employment":"EMPLOYEE","contracted_weekly_minutes":60}`,
			"Idempotency-Key", "r"+site, "Content-Type", "application/json")
		if a.status != 422 || a.slug(t) != "invalid-site-code" {
			t.Errorf("register site %q = %d %s, want 422 invalid-site-code", site, a.status, a.body)
		}
	}
}
