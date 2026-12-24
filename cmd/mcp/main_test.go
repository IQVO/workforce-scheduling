package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	inboundmcp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/composition"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.mcpAddr != ":8090" || cfg.databaseURL != "postgres://db" || cfg.migrationsURL != "postgres://db" || cfg.serviceName != "workforce-scheduling-mcp" || cfg.logLevel != "" {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLoadConfigReadsEveryVariable(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"DATABASE_URL": "postgres://db", "MIGRATIONS_DATABASE_URL": "postgres://direct", "MCP_ADDR": ":9191", "LOG_LEVEL": "debug",
		"OTEL_SERVICE_NAME": "mcp-x", "OTEL_EXPORTER_OTLP_ENDPOINT": "collector:4317", "SERVICE_VERSION": "1.2.3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.mcpAddr != ":9191" || cfg.migrationsURL != "postgres://direct" || cfg.logLevel != "debug" || cfg.serviceName != "mcp-x" || cfg.otlpEndpoint != "collector:4317" || cfg.serviceVersion != "1.2.3" {
		t.Fatalf("config = %+v", cfg)
	}
}

// A missing DATABASE_URL is a boot error that names it, before anything else runs; this binary asks for no Kafka.
func TestLoadConfigNamesTheMissingDatabaseAndAsksForNoKafka(t *testing.T) {
	_, err := loadConfig(env(nil))
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || strings.Contains(err.Error(), "KAFKA") {
		t.Fatalf("error = %v", err)
	}
	if err := runWith(context.Background(), env(nil), nil); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("runWith without DATABASE_URL = %v", err)
	}
}

// The handler is mounted at / and /mcp, GET /healthz answers with no credential, and the probe is never an MCP call.
func TestRouterMountsTheHandlerAtRootAndMCPAndServesHealthz(t *testing.T) {
	var seen []string
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusAccepted)
	})
	srv := httptest.NewServer(newRouter(stub, "test"))
	defer srv.Close()
	for _, path := range []string{"/", "/mcp"} {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Errorf("POST %s = %d, want the handler's 202", path, resp.StatusCode)
		}
	}
	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != `{"status":"ok"}` || resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("healthz = %d %q %v", resp.StatusCode, body, resp.Header)
	}
	if len(seen) != 2 {
		t.Fatalf("the handler saw %v, want the two POSTs and not the probe", seen)
	}
}

// The probe is not instrumented: GET /healthz reaches the RED histogram never, a call to the handler does, once.
func TestTheProbeIsNotCountedByTheRequestDurationHistogram(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	srv := httptest.NewServer(newRouter(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }), "probe-test"))
	defer srv.Close()
	for _, call := range []func() (*http.Response, error){
		func() (*http.Response, error) { return http.Get(srv.URL + "/healthz") },
		func() (*http.Response, error) { return http.Get(srv.URL + "/healthz") },
		func() (*http.Response, error) {
			return http.Post(srv.URL+"/mcp", "application/json", strings.NewReader("{}"))
		},
	} {
		resp, err := call()
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var counted uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if h, ok := m.Data.(metricdata.Histogram[float64]); ok && m.Name == "http.server.request.duration" {
				for _, dp := range h.DataPoints {
					counted += dp.Count
				}
			}
		}
	}
	if counted != 1 {
		t.Fatalf("the request duration histogram counted %d requests, want the one call of the handler and none of the two probes", counted)
	}
}

// buildDeps hands the adapter the very use cases of the shared composition, every one of them, and the guard of the write.
func TestBuildDepsWiresEveryUseCaseOfTheSharedComposition(t *testing.T) {
	uc := composition.UseCases{
		Calendar: &usecases.Service{}, Profiles: &usecases.ProfileService{}, Rules: &usecases.RulesService{},
		Schedules: &usecases.ScheduleService{}, Coverage: &usecases.CoverageService{},
	}
	d := buildDeps(uc)
	if d.Calendar != uc.Calendar || d.Profiles != uc.Profiles || d.Rules != uc.Rules || d.Schedules != uc.Schedules || d.Coverage != uc.Coverage {
		t.Fatalf("buildDeps did not pass the use cases through: %+v", d)
	}
	if d.Idempotency.Clock == nil {
		t.Fatal("the idempotency guard has no clock")
	}
}

// With a store and a unit of work the surface is the full 14 tools: thirteen reads and the one write.
func TestTheProductionDepsAdvertiseTheFourteenTools(t *testing.T) {
	uc := composition.UseCases{
		Calendar: &usecases.Service{}, Profiles: &usecases.ProfileService{}, Rules: &usecases.RulesService{},
		Schedules: &usecases.ScheduleService{}, Coverage: &usecases.CoverageService{}, Idempotency: stubStore{}, UoW: stubUoW{},
	}
	ct, st := sdk.NewInMemoryTransports()
	ss, err := inboundmcp.NewServer(buildDeps(uc)).Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	res, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	for _, tool := range res.Tools {
		if tool.Annotations != nil && !tool.Annotations.ReadOnlyHint {
			writes++
		}
	}
	if len(res.Tools) != 14 || writes != 1 {
		t.Fatalf("%d tools, %d of them writes; want 14 and 1", len(res.Tools), writes)
	}
}

// This binary starts no consumer, but it judges the rows a publication creates: it reads ATTENDANCE_CONSUMER_GROUP for the one
// thing the judgement needs of it, whether the facts of the floor are collected, so it never judges a no show where cmd/api
// would not. Both default to off, and a group that is not a name is a boot error naming the variable.
func TestLoadConfigReadsTheGroupOnlyToKnowWhetherTheFloorIsCollected(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://db"}
	cfg, err := loadConfig(env(base))
	if err != nil || cfg.adherence.FactsCollected {
		t.Fatalf("no group: %+v %v", cfg.adherence, err)
	}
	withGroup := map[string]string{"DATABASE_URL": "postgres://db", composition.EnvConsumerGroup: " workforce-scheduling-attendance "}
	cfg, err = loadConfig(env(withGroup))
	if err != nil || !cfg.adherence.FactsCollected {
		t.Fatalf("a group: %+v %v", cfg.adherence, err)
	}
	for _, bad := range []string{"a b", "g\nx", "g/x", "é"} {
		_, err := loadConfig(env(map[string]string{"DATABASE_URL": "postgres://db", composition.EnvConsumerGroup: bad}))
		if err == nil || !strings.Contains(err.Error(), composition.EnvConsumerGroup) {
			t.Errorf("group %q: %v", bad, err)
		}
	}
}
