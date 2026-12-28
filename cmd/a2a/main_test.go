package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	inbounda2a "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"
)

// publishVerb finds the verb; "published" and "publishedHeads" are facts of the roster and are not it.
var publishVerb = regexp.MustCompile(`(?i)\bpublish(es)?\b`)

const publicURL = "http://workforce-scheduling-a2a.warehouse-systems.svc.cluster.local:8093/"

// quiet keeps the request lines of a router out of the output of the test.
func quiet(t *testing.T) {
	t.Helper()
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func complete() map[string]string {
	return map[string]string{"DATABASE_URL": "postgres://db", "A2A_AGENT_URL": publicURL}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(complete()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.a2aAddr != ":8093" || cfg.agentURL != publicURL || cfg.databaseURL != "postgres://db" || cfg.migrationsURL != "postgres://db" || cfg.serviceName != "workforce-scheduling-a2a" || cfg.logLevel != "" {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestLoadConfigReadsEveryVariable(t *testing.T) {
	m := complete()
	for k, v := range map[string]string{
		"MIGRATIONS_DATABASE_URL": "postgres://direct", "A2A_ADDR": ":9393", "LOG_LEVEL": "debug", "OTEL_SERVICE_NAME": "a2a-x",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "collector:4317", "SERVICE_VERSION": "1.2.3",
	} {
		m[k] = v
	}
	cfg, err := loadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.a2aAddr != ":9393" || cfg.migrationsURL != "postgres://direct" || cfg.logLevel != "debug" || cfg.serviceName != "a2a-x" || cfg.otlpEndpoint != "collector:4317" || cfg.serviceVersion != "1.2.3" {
		t.Fatalf("config = %+v", cfg)
	}
}

// Each refusal is a boot error that names its variable, raised before anything is dialled or bound. The binary asks for no Kafka
// and no consumer group: it reads and writes nothing.
func TestLoadConfigNamesWhatIsMissingOrWrong(t *testing.T) {
	for name, c := range map[string]struct {
		mutate func(map[string]string)
		want   string
	}{
		"no database":               {func(m map[string]string) { delete(m, "DATABASE_URL") }, "DATABASE_URL"},
		"no public url":             {func(m map[string]string) { delete(m, "A2A_AGENT_URL") }, "A2A_AGENT_URL"},
		"a blank public url":        {func(m map[string]string) { m["A2A_AGENT_URL"] = "   " }, "A2A_AGENT_URL"},
		"a relative public url":     {func(m map[string]string) { m["A2A_AGENT_URL"] = "/api/a2a/workforce-scheduling" }, "A2A_AGENT_URL"},
		"a url with no host":        {func(m map[string]string) { m["A2A_AGENT_URL"] = "http:///a2a" }, "A2A_AGENT_URL"},
		"a scheme that is not http": {func(m map[string]string) { m["A2A_AGENT_URL"] = "ftp://agents.example.com/" }, "A2A_AGENT_URL"},
		"a host with no scheme":     {func(m map[string]string) { m["A2A_AGENT_URL"] = "agents.example.com:8093" }, "A2A_AGENT_URL"},
		"localhost":                 {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://localhost:8093/" }, "A2A_AGENT_URL"},
		"LOCALHOST in capitals":     {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://LocalHost:8093/" }, "A2A_AGENT_URL"},
		"a name under localhost":    {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://agent.localhost/" }, "A2A_AGENT_URL"},
		"the loopback address":      {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://127.0.0.1:8093/" }, "A2A_AGENT_URL"},
		"another loopback address":  {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://127.1.2.3/" }, "A2A_AGENT_URL"},
		"the ipv6 loopback":         {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://[::1]:8093/" }, "A2A_AGENT_URL"},
		"the unspecified address":   {func(m map[string]string) { m["A2A_AGENT_URL"] = "http://0.0.0.0:8093/" }, "A2A_AGENT_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			m := complete()
			c.mutate(m)
			_, err := loadConfig(env(m))
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "KAFKA") {
				t.Fatalf("error = %v, want one naming %s", err, c.want)
			}
			if err := runWith(context.Background(), env(m), nil); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("runWith = %v, want the same refusal before anything runs", err)
			}
		})
	}
}

// A public address of the cluster or of the internet is accepted as written: the card advertises exactly what was given.
func TestLoadConfigAcceptsAPublicURLAsWritten(t *testing.T) {
	for _, u := range []string{publicURL, "https://agents.example.com/api/a2a/workforce-scheduling", "http://10.0.3.7:8093/", "http://workforce-scheduling-a2a:8093/a2a"} {
		m := complete()
		m["A2A_AGENT_URL"] = u
		cfg, err := loadConfig(env(m))
		if err != nil || cfg.agentURL != u {
			t.Errorf("%s: cfg %q, err %v", u, cfg.agentURL, err)
		}
	}
}

func testCard() *a2a.AgentCard {
	return inbounda2a.Card(inbounda2a.Config{AgentURL: publicURL, Version: agentVersion})
}

func testRouter(handler http.Handler) http.Handler {
	return newRouter(handler, testCard(), "test")
}

// The agent card is served at the well-known path with the public URL of the configuration and the two skills, and the card
// holds no local address and no security scheme.
func TestTheCardIsServedAtTheWellKnownPathWithThePublicURL(t *testing.T) {
	quiet(t)
	h := testRouter(http.NotFoundHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/agent-card.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET agent card: %d", rec.Code)
	}
	var card map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	for _, want := range []string{`"name":"workforce-scheduling"`, publicURL, `"coverage_status"`, `"attendance_status"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the card lacks %s: %s", want, body)
		}
	}
	for _, bad := range []string{"localhost", "127.0.0.1", "securitySchemes"} {
		if strings.Contains(body, bad) {
			t.Errorf("the card holds %q: %s", bad, body)
		}
	}
	if publishVerb.MatchString(body) {
		t.Errorf("the card promises a publication: %s", body)
	}
}

// What the environment names is what the card advertises, end to end through the parser of the variable.
func TestTheCardAdvertisesWhatTheEnvironmentNames(t *testing.T) {
	m := complete()
	m["A2A_AGENT_URL"] = "https://agents.example.com/api/a2a/workforce-scheduling"
	cfg, err := loadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	card := inbounda2a.Card(inbounda2a.Config{AgentURL: cfg.agentURL, Version: agentVersion})
	if got := card.SupportedInterfaces[0].URL; got != m["A2A_AGENT_URL"] {
		t.Fatalf("card URL = %q, want the one of the environment", got)
	}
}

// The handler is mounted at / and /a2a, GET /healthz answers with no credential, and the probe is never a JSON-RPC call.
func TestRouterMountsTheHandlerAtRootAndA2AAndServesHealthz(t *testing.T) {
	quiet(t)
	var seen []string
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusAccepted)
	})
	srv := httptest.NewServer(testRouter(stub))
	defer srv.Close()
	for _, path := range []string{"/", "/a2a"} {
		for _, auth := range []string{"", "Bearer nonsense"} {
			req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader("{}"))
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusAccepted {
				t.Errorf("POST %s with Authorization %q = %d, want the handler's 202: the surface is unauthenticated", path, auth, resp.StatusCode)
			}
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
	if len(seen) != 4 {
		t.Fatalf("the handler saw %v, want the four POSTs and not the probe", seen)
	}
}

// The probe is not instrumented: GET /healthz reaches the RED histogram never, a call to the handler does, once.
func TestTheProbeIsNotCountedByTheRequestDurationHistogram(t *testing.T) {
	quiet(t)
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	srv := httptest.NewServer(newRouter(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }), testCard(), "probe-test"))
	defer srv.Close()
	for _, call := range []func() (*http.Response, error){
		func() (*http.Response, error) { return http.Get(srv.URL + "/healthz") },
		func() (*http.Response, error) { return http.Get(srv.URL + "/healthz") },
		func() (*http.Response, error) {
			return http.Post(srv.URL+"/a2a", "application/json", strings.NewReader("{}"))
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

func TestTheRouterLogsNoPathAndRecoversPanics(t *testing.T) {
	logs := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h := testRouter(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("EMP-SECRET") }))
	get := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}
	if code := get("/healthz"); code != http.StatusOK || logs.Len() != 0 {
		t.Fatalf("healthz = %d, logs %q", code, logs.String())
	}
	if code := get("/a2a"); code != http.StatusInternalServerError {
		t.Fatalf("status = %d", code)
	}
	if text := logs.String(); strings.Contains(text, "EMP-SECRET") || !strings.Contains(text, "handler panicked") || !strings.Contains(text, `"request_id"`) {
		t.Errorf("logs = %s", text)
	}
}
