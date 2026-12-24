package mcp

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/domain/schedule"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

type sqlErr struct{ code string }

func (e sqlErr) Error() string    { return "pq: boom " + e.code }
func (e sqlErr) SQLState() string { return e.code }

func TestMapErrorKeepsTheSlugOfATypedErrorAndItsClass(t *testing.T) {
	for _, tc := range []struct {
		err       error
		slug      string
		retryable bool
	}{
		{schedule.ErrAlreadyPublished, "schedule-already-published", false},
		{fmt.Errorf("wrapped: %w", schedule.ErrQualificationMissing), "qualification-missing", true},
		{ports.ErrNotFound, "not-found", true},
		{shared.ErrInvalidSiteCode, "invalid-site-code", false},
		{errKeyReused, "idempotency-key-reused", false},
	} {
		te := mapError(tc.err)
		if te.slug != tc.slug || te.retryable != tc.retryable || te.detail != tc.err.Error() {
			t.Errorf("mapError(%v) = %+v, want slug %s retryable %v", tc.err, te, tc.slug, tc.retryable)
		}
	}
}

// An error outside the catalogue is internal-error and retryable (nothing was stored, so the key is free), and its cause is
// not in the answer.
func TestAnUnexpectedErrorIsInternalAndRetryable(t *testing.T) {
	te := mapError(errors.New("boom"))
	if te.slug != "internal-error" || !te.retryable || te.detail == "boom" {
		t.Fatalf("mapError = %+v, want internal-error, retryable, without the cause", te)
	}
}

func TestMapErrorNamesATransientDatabaseErrorRetryableAndHidesAnythingElse(t *testing.T) {
	for _, err := range []error{sqlErr{"40001"}, sqlErr{"57014"}, sqlErr{"08006"}, sqlErr{"53300"}, &net.OpError{Op: "dial", Err: errors.New("refused")}} {
		if te := mapError(fmt.Errorf("save: %w", err)); te.slug != "temporarily-unavailable" || !te.retryable {
			t.Errorf("mapError(%v) = %+v", err, te)
		}
	}
	for _, err := range []error{sqlErr{"23505"}, sqlErr{"42P01"}, errors.New("boom: password authentication failed for user x\nforged line")} {
		te := mapError(err)
		if te.slug != "internal-error" || strings.Contains(te.detail, "password") || strings.Contains(te.detail, "23505") || strings.Contains(te.detail, "boom") {
			t.Errorf("mapError(%v) = %+v leaks the cause", err, te)
		}
	}
}

func TestMapErrorListsAtMostTheViolationsOfTheDomainAndCountsAll(t *testing.T) {
	np := &schedule.NotPublishableError{Total: 130}
	for i := 0; i < schedule.MaxListedViolations; i++ {
		err := schedule.ErrRestRule
		if i == 1 {
			err = errors.New("a rule outside the catalogue")
		}
		np.Violations = append(np.Violations, schedule.Violation{Err: err, Associate: "EMP-1", Shift: "0194f3c2-7b1a-7c3e-8a5d-1234567890ab", Detail: "rest 600 of 660"})
	}
	te := mapError(fmt.Errorf("publish: %w", np))
	if te.slug != "schedule-not-publishable" || !te.retryable || te.total != 130 || len(te.violations) != 100 {
		t.Fatalf("mapError = slug %s retryable %v total %d listed %d", te.slug, te.retryable, te.total, len(te.violations))
	}
	if v := te.violations[0]; v.Code != "rest-rule-broken" || v.AssociateID != "EMP-1" || v.Detail != "rest 600 of 660" {
		t.Errorf("violation = %+v", v)
	}
	if te.violations[1].Code != "internal-error" {
		t.Errorf("a violation outside the catalogue = %+v, want internal-error", te.violations[1])
	}
	if v, n := violationsOf(schedule.ErrAlreadyPublished); v != nil || n != 0 {
		t.Errorf("another error lists violations: %v %d", v, n)
	}
}

func TestReplayOfReadsTheClassOfACatalogueEntryOrOfAStoredRefusal(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want replayClass
	}{
		{schedule.ErrAlreadyPublished, replayFinal}, {schedule.ErrNotPublishable, replayRetryable}, {errors.New("unknown"), replayUnset},
		{toolError("x", "y"), replayFinal}, {&toolErr{slug: "x", retryable: true}, replayRetryable},
	} {
		if got := replayOf(tc.err); got != tc.want {
			t.Errorf("replayOf(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
}

func TestParseCoverageURI(t *testing.T) {
	shift, path, err := parseCoverageURI("coverage://0194f3c2-7b1a-7c3e-8a5d-1234567890ab/PICK")
	if err != nil || shift != "0194f3c2-7b1a-7c3e-8a5d-1234567890ab" || path != "PICK" {
		t.Fatalf("parse = %q %q %v", shift, path, err)
	}
	for _, bad := range []string{"", "coverage:/a/b", "coverage://a", "coverage://a/", "coverage:///b", "coverage://a/b/c", "http://a/b"} {
		if _, _, err := parseCoverageURI(bad); err == nil {
			t.Errorf("%q was parsed", bad)
		}
	}
}

func TestStorageKeysNeverMeetTheRESTKeys(t *testing.T) {
	a, b := storageKey("publish_work_schedule", "k1"), storageKey("publish_work_schedule", "k2")
	if a == b || a == storageKey("another_tool", "k1") || !strings.HasPrefix(a, "mcp:") || len(a) > 128 || a == "k1" {
		t.Fatalf("storage keys = %q %q", a, b)
	}
	if fingerprint("t", "a", "b") == fingerprint("t", "ab") || fingerprint("t", "a") == fingerprint("u", "a") {
		t.Fatal("the fingerprint does not tell arguments apart")
	}
	if !validIdempotencyKey("a") || validIdempotencyKey("") || validIdempotencyKey("a b\x7f") {
		t.Fatal("key validity")
	}
}
