package http_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

func TestReadyzFlipsToNotReadyOnTheDrainGateAndHealthzStaysUp(t *testing.T) {
	gate := inboundhttp.NewReadiness(0, 0)
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) { s.Readiness = gate })
	if a := f.get("/readyz"); a.status != 200 {
		t.Fatalf("before the drain = %d", a.status)
	}
	gate.SetNotReady()
	a := f.get("/readyz")
	if a.status != 503 || strings.TrimSpace(string(a.body)) != `{"status":"not_ready"}` {
		t.Fatalf("draining = %d %s", a.status, a.body)
	}
	if h := f.get("/healthz"); h.status != 200 {
		t.Fatalf("healthz while draining = %d", h.status)
	}
}

func TestReadyzNamesTheFailingDependencyAndCachesTheVerdict(t *testing.T) {
	calls, down := 0, true
	dep := inboundhttp.Dependency{Name: "postgres", Check: func(context.Context) error {
		calls++
		if down {
			return errors.New("connection refused")
		}
		return nil
	}}
	gate := inboundhttp.NewReadiness(time.Hour, time.Second, dep)
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) { s.Readiness = gate })
	a := f.get("/readyz")
	if a.status != 503 || a.slug(t) != "dependency-unavailable" || !strings.Contains(string(a.body), "postgres") || strings.Contains(string(a.body), "refused") {
		t.Fatalf("down = %d %s", a.status, a.body)
	}
	down = false
	f.get("/readyz")
	if calls != 1 {
		t.Fatalf("the verdict was not cached: %d checks", calls)
	}
}

func TestMetricsRouteServesTheHandlerAndObserveSeesTheRoutePattern(t *testing.T) {
	var seen []string
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) {
		s.Metrics = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("# metrics\n")) })
		s.Observe = func(method, route string, status int, _ time.Duration) {
			seen = append(seen, method+" "+route+" "+itoa(status))
		}
	})
	if a := f.get("/metrics"); a.status != 200 || string(a.body) != "# metrics\n" {
		t.Fatalf("metrics = %d %s", a.status, a.body)
	}
	f.get("/scheduled-shifts/0194f3c2-7b1a-7c3e-8a5d-000000000fff")
	f.get("/nowhere/at/all")
	want := []string{"GET /metrics 200", "GET /scheduled-shifts/{id} 404", "GET unmatched 404"}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("observed %v, want %v", seen, want)
	}
}

func TestAPanickingHandlerIsA500ProblemThatDoesNotEchoThePanic(t *testing.T) {
	f := newFixtureWith(t, func(_ *usecases.Deps, s *inboundhttp.Server) {
		s.Metrics = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("secret internals") })
	})
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), "internal-error") {
		t.Fatalf("panic answer = %d %s", rec.Code, rec.Body)
	}
}
