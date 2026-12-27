// Package http is the REST inbound adapter: every route of apis/openapi.yaml on a chi router, RFC
// 7807 problem documents for every error, the Idempotency-Key middleware on every POST and PUT and
// the liveness, readiness and metrics endpoints. It has no auth middleware (fleet decision
// 2026-09-11; internal/architecture's TestNoAuthMiddlewareReintroduced).
package http

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.20.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/application/ports"
	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// DefaultServiceName names the server spans and metrics when Server.ServiceName is empty.
const DefaultServiceName = "workforce-scheduling"

// Server holds the use cases and the ports the handlers and middleware call.
type Server struct {
	// Service runs every command and query of the shift calendar.
	Service *usecases.Service
	// Profiles runs every command and query of the work profile. It must be set: a router without it
	// refuses to build (NewRouter panics), because its routes would fail on the first request.
	Profiles *usecases.ProfileService
	// Rules runs the commands and queries of the work rule policy of a site. It must be set, like Profiles.
	Rules *usecases.RulesService
	// Schedules runs the commands and queries of the work schedules (the roster). It must be set, like Profiles.
	Schedules *usecases.ScheduleService
	// TimeOff runs the commands and queries of the time off requests. It must be set, like Profiles.
	TimeOff *usecases.TimeOffService
	// Flex runs the commands and queries of the flex offers. It must be set, like Profiles.
	Flex *usecases.FlexService
	// Coverage answers the reads of the coverage read model. It must be set, like Profiles.
	Coverage *usecases.CoverageService
	// Adherence answers the reads of the adherence read model. It must be set, like Coverage.
	Adherence *usecases.AdherenceService
	// Proposals computes the proposed rosters (ADR 0020). It must be set, like Coverage.
	Proposals *usecases.ProposalService

	// Idempotency and UoW back the Idempotency-Key middleware of every POST and PUT. Both must be
	// set: a router without them refuses to build (NewRouter panics), because an unwrapped command
	// route would silently run twice on a retry.
	Idempotency ports.IdempotencyStore
	UoW         ports.UnitOfWork
	// Now stamps the stored idempotency answers (time.Now when nil).
	Now func() time.Time

	// Readiness backs GET /readyz: the drain gate plus the Postgres check (NewReadiness). Nil means
	// always ready.
	Readiness *Readiness
	// Metrics backs GET /metrics (a Prometheus handler built by cmd/); nil leaves the route
	// unregistered.
	Metrics http.Handler
	// Observe is told about every finished request (route pattern, never the raw path, so labels
	// stay bounded); nil observes nothing.
	Observe func(method, route string, status int, took time.Duration)
	// Logger receives one line per request (method, route pattern, status, duration; never a body
	// or a query value). Nil logs nothing.
	Logger *slog.Logger
	// ServiceName names the server spans and the request-duration histogram.
	ServiceName string
}

// route is one operation of the API: its method, chi pattern, handler and whether it is wrapped by
// the Idempotency-Key middleware. apis/openapi.yaml lists the same set (TestRoutesAndSpecAgree).
type route struct {
	operationID     string
	method, pattern string
	handler         func(*Server) http.HandlerFunc
	keyed           bool
}

// routes is every operation of the API, in the order of the spec.
var routes = []route{
	{"definePattern", http.MethodPost, "/sites/{site}/shift-patterns", func(s *Server) http.HandlerFunc { return s.handleDefinePattern }, true},
	{"listPatterns", http.MethodGet, "/sites/{site}/shift-patterns", func(s *Server) http.HandlerFunc { return s.handleListPatterns }, false},
	{"getPattern", http.MethodGet, "/sites/{site}/shift-patterns/{code}", func(s *Server) http.HandlerFunc { return s.handleGetPattern }, false},
	{"redefinePattern", http.MethodPut, "/sites/{site}/shift-patterns/{code}", func(s *Server) http.HandlerFunc { return s.handleRedefinePattern }, true},
	{"retirePattern", http.MethodPost, "/sites/{site}/shift-patterns/{code}/retirements", func(s *Server) http.HandlerFunc { return s.handleRetirePattern }, true},
	{"scheduleRange", http.MethodPost, "/sites/{site}/shift-patterns/{code}/schedulings", func(s *Server) http.HandlerFunc { return s.handleScheduleRange }, true},
	{"createShift", http.MethodPost, "/sites/{site}/scheduled-shifts", func(s *Server) http.HandlerFunc { return s.handleCreateShift }, true},
	{"listShifts", http.MethodGet, "/sites/{site}/scheduled-shifts", func(s *Server) http.HandlerFunc { return s.handleListShifts }, false},
	{"getShift", http.MethodGet, "/scheduled-shifts/{id}", func(s *Server) http.HandlerFunc { return s.handleGetShift }, false},
	{"rescheduleShift", http.MethodPost, "/scheduled-shifts/{id}/reschedules", func(s *Server) http.HandlerFunc { return s.handleRescheduleShift }, true},
	{"cancelShift", http.MethodPost, "/scheduled-shifts/{id}/cancellations", func(s *Server) http.HandlerFunc { return s.handleCancelShift }, true},
	{"setWorkRules", http.MethodPut, "/sites/{site}/work-rules", func(s *Server) http.HandlerFunc { return s.handleSetWorkRules }, true},
	{"getWorkRules", http.MethodGet, "/sites/{site}/work-rules", func(s *Server) http.HandlerFunc { return s.handleGetWorkRules }, false},
	{"listWorkRules", http.MethodGet, "/work-rules", func(s *Server) http.HandlerFunc { return s.handleListWorkRules }, false},
	{"openSchedule", http.MethodPost, "/sites/{site}/work-schedules", func(s *Server) http.HandlerFunc { return s.handleOpenSchedule }, true},
	{"listSchedules", http.MethodGet, "/work-schedules", func(s *Server) http.HandlerFunc { return s.handleListSchedules }, false},
	{"getSchedule", http.MethodGet, "/sites/{site}/work-schedules/{from}/{to}", func(s *Server) http.HandlerFunc { return s.handleGetSchedule }, false},
	{"assignAssociate", http.MethodPost, "/sites/{site}/work-schedules/{from}/{to}/assignments", func(s *Server) http.HandlerFunc { return s.handleAssignAssociate }, true},
	{"unassignAssociate", http.MethodPost, "/sites/{site}/work-schedules/{from}/{to}/unassignments", func(s *Server) http.HandlerFunc { return s.handleUnassignAssociate }, true},
	{"publishSchedule", http.MethodPost, "/sites/{site}/work-schedules/{from}/{to}/publications", func(s *Server) http.HandlerFunc { return s.handlePublishSchedule }, true},
	{"proposeSchedule", http.MethodPost, "/sites/{site}/schedule-proposals", func(s *Server) http.HandlerFunc { return s.handleProposeSchedule }, false},
	{"requestTimeOff", http.MethodPost, "/sites/{site}/time-off-requests", func(s *Server) http.HandlerFunc { return s.handleRequestTimeOff }, true},
	{"listTimeOff", http.MethodGet, "/time-off-requests", func(s *Server) http.HandlerFunc { return s.handleListTimeOff }, false},
	{"getTimeOff", http.MethodGet, "/time-off-requests/{id}", func(s *Server) http.HandlerFunc { return s.handleGetTimeOff }, false},
	{"approveTimeOff", http.MethodPost, "/time-off-requests/{id}/approvals", func(s *Server) http.HandlerFunc { return s.handleApproveTimeOff }, true},
	{"declineTimeOff", http.MethodPost, "/time-off-requests/{id}/declinations", func(s *Server) http.HandlerFunc { return s.handleDeclineTimeOff }, true},
	{"cancelTimeOff", http.MethodPost, "/time-off-requests/{id}/cancellations", func(s *Server) http.HandlerFunc { return s.handleCancelTimeOff }, true},
	{"openFlexOffer", http.MethodPost, "/sites/{site}/flex-offers", func(s *Server) http.HandlerFunc { return s.handleOpenFlexOffer }, true},
	{"listFlexOffers", http.MethodGet, "/flex-offers", func(s *Server) http.HandlerFunc { return s.handleListFlexOffers }, false},
	{"getFlexOffer", http.MethodGet, "/flex-offers/{id}", func(s *Server) http.HandlerFunc { return s.handleGetFlexOffer }, false},
	{"acceptFlexOffer", http.MethodPost, "/flex-offers/{id}/acceptances", func(s *Server) http.HandlerFunc { return s.handleAcceptFlexOffer }, true},
	{"closeFlexOffer", http.MethodPost, "/flex-offers/{id}/closures", func(s *Server) http.HandlerFunc { return s.handleCloseFlexOffer }, true},
	{"listCoverage", http.MethodGet, "/coverage", func(s *Server) http.HandlerFunc { return s.handleListCoverage }, false},
	{"listUnmatchedPlans", http.MethodGet, "/coverage/unmatched", func(s *Server) http.HandlerFunc { return s.handleListUnmatchedPlans }, false},
	{"getCoverage", http.MethodGet, "/coverage/{scheduled_shift_id}/{path_id}", func(s *Server) http.HandlerFunc { return s.handleGetCoverage }, false},
	{"listAdherence", http.MethodGet, "/adherence", func(s *Server) http.HandlerFunc { return s.handleListAdherence }, false},
	{"listUnmatchedAttendance", http.MethodGet, "/adherence/unmatched", func(s *Server) http.HandlerFunc { return s.handleListUnmatchedAttendance }, false},
	{"getAdherence", http.MethodGet, "/adherence/{scheduled_shift_id}/{associate_id}", func(s *Server) http.HandlerFunc { return s.handleGetAdherence }, false},
	{"registerProfile", http.MethodPost, "/work-profiles", func(s *Server) http.HandlerFunc { return s.handleRegisterProfile }, true},
	{"listProfiles", http.MethodGet, "/work-profiles", func(s *Server) http.HandlerFunc { return s.handleListProfiles }, false},
	{"getProfile", http.MethodGet, "/work-profiles/{associate_id}", func(s *Server) http.HandlerFunc { return s.handleGetProfile }, false},
	{"changeContract", http.MethodPut, "/work-profiles/{associate_id}/contract", func(s *Server) http.HandlerFunc { return s.handleChangeContract }, true},
	{"grantQualification", http.MethodPost, "/work-profiles/{associate_id}/qualifications", func(s *Server) http.HandlerFunc { return s.handleGrantQualification }, true},
	{"revokeQualification", http.MethodPost, "/work-profiles/{associate_id}/qualification-revocations", func(s *Server) http.HandlerFunc { return s.handleRevokeQualification }, true},
}

// requireServices panics, as a router does that has no store, when a service the routes call is missing: a nil service is a
// wiring defect that would otherwise be a panic in the first request.
func (s *Server) requireServices() {
	for _, need := range []struct {
		present bool
		what    string
	}{
		{s.Profiles != nil, "work profile"}, {s.Rules != nil, "work rules"}, {s.Schedules != nil, "work schedule"}, {s.TimeOff != nil, "time off"},
		{s.Flex != nil, "flex offer"}, {s.Coverage != nil, "coverage"}, {s.Adherence != nil, "adherence"}, {s.Proposals != nil, "proposal"},
	} {
		if !need.present {
			panic("http: the router needs the " + need.what + " service")
		}
	}
}

// NewRouter builds the chi router for every route of apis/openapi.yaml.
func NewRouter(s *Server) http.Handler {
	keyed := s.keyed() // first: a router without a store refuses to build
	s.requireServices()
	r := chi.NewRouter()
	name := s.ServiceName
	if name == "" {
		name = DefaultServiceName
	}
	r.Use(middleware.RequestID)
	r.Use(s.observe)
	r.Use(apiHeaders)
	r.Use(otelchi.Middleware(name, otelchi.WithChiRoutes(r), otelchi.WithFilter(func(r *http.Request) bool { return !isProbe(r) })))
	r.Use(redactTarget)
	duration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(name))
	r.Use(func(next http.Handler) http.Handler {
		measured := duration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if isProbe(req) {
				next.ServeHTTP(w, req)
				return
			}
			measured.ServeHTTP(w, req)
		})
	})
	r.Use(s.requestLog)
	r.Use(recoverPanic)
	// A NUL (U+0000) in the path, the query or a body is a uniform client error, never a Postgres
	// 22021 -> 500; it runs before the route-scoped idempotency middleware so a rejected request
	// never records its key.
	r.Use(rejectNUL)
	r.Use(rejectBadQuery)
	r.Get("/healthz", handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	if s.Metrics != nil {
		r.Method(http.MethodGet, "/metrics", s.Metrics)
	}
	for _, rt := range routes {
		h := rt.handler(s)
		switch {
		case rt.keyed:
			r.With(bodyRules, keyed).Method(rt.method, rt.pattern, h)
		case rt.method == http.MethodPost: // a POST that is a question, not a command: it has a body and no key
			r.With(bodyRules).Method(rt.method, rt.pattern, h)
		default:
			r.Method(rt.method, rt.pattern, h)
		}
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeProblem(w, r, notFoundResource, "no such path") })
	r.MethodNotAllowed(methodNotAllowedFor(r))
	return r
}

// keyed returns the Idempotency-Key middleware; it panics without a store, so the shipped router
// can never run a command route unwrapped.
func (s *Server) keyed() func(http.Handler) http.Handler {
	if s.Idempotency == nil || s.UoW == nil {
		panic("http: the router needs an idempotency store and a unit of work")
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	m := &idempotency{store: s.Idempotency, uow: s.UoW, now: now}
	return m.wrap
}

// statusRecorder remembers the status a handler wrote.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// routePattern is the chi pattern the request matched, or "unmatched".
func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
		return rc.RoutePattern()
	}
	return "unmatched"
}

// observe reports each finished request to Server.Observe by route pattern.
func (s *Server) observe(next http.Handler) http.Handler {
	if s.Observe == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		s.Observe(r.Method, routePattern(r), rec.status, time.Since(start))
	})
}

// requestLog writes one structured line per request: method, route pattern, status and duration.
// It never logs a body, a header or a query value.
func (s *Server) requestLog(next http.Handler) http.Handler {
	if s.Logger == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		if isProbe(r) {
			return
		}
		s.Logger.LogAttrs(r.Context(), slog.LevelInfo, "request", slog.String("method", r.Method), slog.String("route", routePattern(r)),
			slog.Int("status", rec.status), slog.Duration("duration", time.Since(start)), slog.String("request_id", requestID(r)))
	})
}

// isProbe tells the Kubernetes probes, which are left out of spans, RED metrics and request logs.
func isProbe(r *http.Request) bool { return r.URL.Path == "/healthz" || r.URL.Path == "/readyz" }

// redactTarget replaces the raw path otelchi recorded on the span, which carries associate ids, with the route pattern.
func redactTarget(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { trace.SpanFromContext(r.Context()).SetAttributes(semconv.HTTPTarget(routePattern(r))) }()
		next.ServeHTTP(w, r)
	})
}

// requestID is the request id, bounded and on one line: the caller may send its own in X-Request-Id.
func requestID(r *http.Request) string {
	id := logReplacer.Replace(middleware.GetReqID(r.Context()))
	return id[:min(len(id), 64)]
}

// recoverPanic turns a handler panic into a 500 problem; the panic value is logged, never echoed.
func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p) // net/http aborts the connection and stays quiet about it
				}
				slog.ErrorContext(r.Context(), "handler panicked", "method", logReplacer.Replace(r.Method), "route", routePattern(r))
				writeProblem(w, r, internalProblem, internalProblem.detail)
			}
		}()
		next.ServeHTTP(w, r)
	})
}
