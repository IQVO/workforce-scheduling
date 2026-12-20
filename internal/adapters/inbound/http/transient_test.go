package http_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// A database that cannot be reached, or that is shutting down or full, is the same "retry the same
// request" case as a serialization failure: 503 temporarily-unavailable with Retry-After, never stored.
func TestConnectionAndCapacityErrorsAreARetryable503(t *testing.T) {
	connect := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := pgx.Connect(ctx, "postgres://nobody@127.0.0.1:1/none?connect_timeout=2")
		if err == nil {
			t.Fatal("a connection to a closed port succeeded")
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			t.Fatalf("expected a connect error, got %v", err)
		}
		return err
	}
	errs := map[string]error{
		"pgconn connect error":      connect(),
		"connection reset":          &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET},
		"08000 connection":          &pgconn.PgError{Code: "08000"},
		"08003 does not exist":      &pgconn.PgError{Code: "08003"},
		"08006 connection failure":  &pgconn.PgError{Code: "08006"},
		"57P01 admin shutdown":      &pgconn.PgError{Code: "57P01"},
		"57P02 crash shutdown":      &pgconn.PgError{Code: "57P02"},
		"57P03 cannot connect now":  &pgconn.PgError{Code: "57P03"},
		"53300 too many conns":      &pgconn.PgError{Code: "53300"},
		"wrapped in the use case":   errors.Join(errors.New("save shift"), &pgconn.PgError{Code: "08006"}),
		"40001 serialization":       &pgconn.PgError{Code: "40001"},
		"57014 statement timeout":   &pgconn.PgError{Code: "57014"},
		"context deadline exceeded": context.DeadlineExceeded,
	}
	for name, cause := range errs {
		f := newFixtureWith(t, func(d *usecases.Deps, _ *inboundhttp.Server) { d.Events = failingEvents{cause} })
		f.definePattern()
		key := "conn-" + name
		a := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, key)
		if a.status != 503 || a.slug(t) != "temporarily-unavailable" || a.header.Get("Retry-After") != "1" {
			t.Errorf("%s = %d %v %.150s, want 503 temporarily-unavailable with Retry-After", name, a.status, a.header.Get("Retry-After"), a.body)
		}
		if again := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, key); again.header.Get("Idempotency-Replayed") != "" {
			t.Errorf("%s: the 503 was stored under its key", name)
		}
	}
}

// Errors that say nothing about the database being away stay 500.
func TestOtherDatabaseErrorsStayInternalErrors(t *testing.T) {
	for _, code := range []string{"23505", "42P01", "22021", "40P01", "53200", "09000", "58000"} {
		f := newFixtureWith(t, func(d *usecases.Deps, _ *inboundhttp.Server) { d.Events = failingEvents{&pgconn.PgError{Code: code}} })
		f.definePattern()
		if a := f.withKey("POST", "/sites/WH1/scheduled-shifts", `{"pattern_code":"DAY","date":"2026-12-21"}`, "other-"+code); a.status != 500 {
			t.Errorf("SQLSTATE %s = %d, want 500", code, a.status)
		}
	}
}

// A handler that aborts with http.ErrAbortHandler aborts the connection: the client sees no response,
// not an empty 200.
func TestAnAbortedHandlerAbortsTheConnection(t *testing.T) {
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) {
		s.Metrics = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	})
	srv := httptest.NewServer(f.h)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err == nil {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("the client got a response: %d %q, want a broken connection", resp.StatusCode, body)
	}
	// the server still serves the next request
	ok, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = ok.Body.Close()
	if ok.StatusCode != 200 {
		t.Fatalf("healthz after the abort = %d", ok.StatusCode)
	}
}
