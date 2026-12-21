package telemetry_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/workforce-scheduling/internal/adapters/outbound/telemetry"
)

func scrape(t *testing.T, m *telemetry.Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	return string(body)
}

func TestThePurgedRowsCounterAddsEveryBatch(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	if got := scrape(t, m); !strings.Contains(got, "workforce_scheduling_idempotency_purged_rows_total 0\n") {
		t.Fatalf("the counter is not exposed at zero:\n%.400s", got)
	}
	m.IdempotencyPurged(500)
	m.IdempotencyPurged(7)
	if got := scrape(t, m); !strings.Contains(got, "workforce_scheduling_idempotency_purged_rows_total 507\n") {
		t.Fatalf("the counter does not hold 507:\n%s", got)
	}
}

func TestRequestsAreCountedByRoutePatternAndStatus(t *testing.T) {
	m, err := telemetry.NewMetrics()
	if err != nil {
		t.Fatal(err)
	}
	m.ObserveHTTP("GET", "/scheduled-shifts/{id}", 404, 20*time.Millisecond)
	m.ObserveHTTP("GET", "/scheduled-shifts/{id}", 404, 30*time.Millisecond)
	got := scrape(t, m)
	if !strings.Contains(got, `workforce_scheduling_http_requests_total{method="GET",route="/scheduled-shifts/{id}",status="404"} 2`) {
		t.Fatalf("request counter:\n%s", got)
	}
	if !strings.Contains(got, `workforce_scheduling_http_request_duration_seconds_count{method="GET",route="/scheduled-shifts/{id}"} 2`) {
		t.Fatalf("duration histogram:\n%s", got)
	}
}
