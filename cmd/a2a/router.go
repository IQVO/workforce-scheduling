package main

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"
)

// newRouter wraps the A2A handler in a small chi router so the binary is deployable behind Kubernetes probes and carries the
// same HTTP RED instrumentation as every other fleet service:
//
//   - otelchi.Middleware starts the request span (named after the route pattern, via WithChiRoutes) and otelchimetric records
//     http.server.request.duration, in that order.
//   - GET /healthz -> 200 {"status":"ok"}. Liveness and readiness probes hit this route. A2A is unauthenticated by decision,
//     so probes need no credentials, and the route leaks no skill, resource or state.
//   - The Agent Card is served at the well-known path /.well-known/agent-card.json (the discovery contract, docs/adr/0022).
//   - The JSON-RPC endpoint is mounted at BOTH "/" (the canonical root, where the gateway rewrites /api/a2a/workforce-scheduling
//     to) and "/a2a" (the fleet's <CTX>_A2A_ENDPOINT convention, mirroring cmd/mcp's dual "/mcp" mount).
//
// No auth middleware is ever added here (TestNoAuthMiddlewareReintroduced). serviceName is the OTEL_SERVICE_NAME resolved by the
// composition root.
func newRouter(a2aHandler http.Handler, card *a2a.AgentCard, serviceName string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints fire every few seconds per pod; excluding them from otelchi spans and the RED histogram keeps dashboards
	// and traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestLog)
	r.Use(recoverPanic)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	r.Handle("/a2a", a2aHandler)
	r.Handle("/", a2aHandler)
	return r
}

// requestLog writes one line per request but the probe: status, duration and request id, never a path, header or body.
func requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(rec, r)
		status := rec.Status()
		if status == 0 {
			status = http.StatusOK
		}
		id := strings.ReplaceAll(strings.ReplaceAll(middleware.GetReqID(r.Context()), "\r", ""), "\n", "")
		slog.InfoContext(r.Context(), "request", "status", status, "duration", time.Since(start), "request_id", id[:min(len(id), 64)])
	})
}

// recoverPanic turns a handler panic into a bare 500; neither the panic value nor the path is logged.
func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				slog.ErrorContext(r.Context(), "handler panicked")
				w.WriteHeader(http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}
