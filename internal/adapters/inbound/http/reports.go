package http

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// DefaultReportsServiceName names the server spans and metrics of the reports process.
const DefaultReportsServiceName = "workforce-scheduling-reports"

// ReportsServer holds what the routes of apis/openapi-reports.yaml call: the read-only KPI reports of ADR 0021. Every route
// is a GET; there is no body, no Idempotency-Key and no write.
type ReportsServer struct {
	// Reports answers every report. It must be set: a router without it refuses to build.
	Reports *usecases.KPIReports
	// Readiness backs GET /readyz (nil: always ready). Observe, Logger and ServiceName are as on Server.
	Readiness *Readiness
	// Metrics backs GET /metrics; nil leaves the route out (the 404 of an unknown path).
	Metrics     http.Handler
	Observe     func(method, route string, status int, took time.Duration)
	Logger      *slog.Logger
	ServiceName string
}

// reportRoute is one operation of the reports API; apis/openapi-reports.yaml lists the same set (TestReportsRoutesAndSpecAgree).
type reportRoute struct {
	operationID string
	pattern     string
	handler     func(*ReportsServer) http.HandlerFunc
}

var reportRoutes = []reportRoute{
	{"getCoverageReport", "/reports/coverage", func(s *ReportsServer) http.HandlerFunc { return s.handleCoverage }},
	{"getStabilityReport", "/reports/stability", func(s *ReportsServer) http.HandlerFunc { return s.handleStability }},
	{"getAdherenceReport", "/reports/adherence", func(s *ReportsServer) http.HandlerFunc { return s.handleAdherence }},
	{"getFlexReport", "/reports/flex", func(s *ReportsServer) http.HandlerFunc { return s.handleFlex }},
	{"getOvertimeDaysReport", "/reports/overtime/days", func(s *ReportsServer) http.HandlerFunc { return s.handleOvertimeDays }},
	{"getOvertimeWeeksReport", "/reports/overtime/weeks", func(s *ReportsServer) http.HandlerFunc { return s.handleOvertimeWeeks }},
	{"getSummaryReport", "/reports/summary", func(s *ReportsServer) http.HandlerFunc { return s.handleSummary }},
	{"getReportFreshness", "/reports/freshness", func(s *ReportsServer) http.HandlerFunc { return s.handleFreshness }},
}

// NewReportsRouter builds the chi router of the reports process. It shares the middleware of the REST API (request id, span,
// duration, request log, recover, the refusal of a NUL and of a bad query string) and none of its commands.
func NewReportsRouter(s *ReportsServer) http.Handler {
	if s.Reports == nil {
		panic("http: the reports router needs the KPI reports")
	}
	base := &Server{Readiness: s.Readiness, Observe: s.Observe, Logger: s.Logger, ServiceName: s.ServiceName}
	name := s.ServiceName
	if name == "" {
		name = DefaultReportsServiceName
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(base.observe)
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
	r.Use(base.requestLog)
	r.Use(recoverPanic)
	r.Use(rejectNUL)
	r.Use(rejectBadQuery)
	r.Get("/healthz", handleHealthz)
	r.Get("/readyz", base.handleReadyz)
	if s.Metrics != nil {
		r.Method(http.MethodGet, "/metrics", s.Metrics)
	}
	for _, rt := range reportRoutes {
		r.Method(http.MethodGet, rt.pattern, rt.handler(s))
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { writeProblem(w, r, notFoundResource, "no such path") })
	r.MethodNotAllowed(methodNotAllowedFor(r))
	return r
}

// reportQuery reads the query string of a report: the site, from and to are required and written exactly (a site with
// surrounding whitespace or a date that is not YYYY-MM-DD is refused here, before any use case), and a paged report also takes
// limit and cursor. Nothing else is a parameter.
func reportQuery(r *http.Request, paged bool) (usecases.KPIQuery, error) {
	var q usecases.KPIQuery
	allowed := []string{"site", "from", "to"}
	if paged {
		allowed = append(allowed, "limit", "cursor")
	}
	if name := unknownParam(r, allowed...); name != "" {
		return q, errUnknownQuery(name)
	}
	var err error
	if q.Site, err = singleQuery(r, "site"); err != nil {
		return q, err
	}
	if q.Site == "" {
		return q, invalidQuery("site", "is required")
	}
	if exactSite(q.Site) != nil {
		return q, invalidQuery("site", "must be a valid site code, written exactly (no surrounding whitespace)")
	}
	if q.From, err = queryDate(r, "from"); err != nil {
		return q, err
	}
	if q.To, err = queryDate(r, "to"); err != nil {
		return q, err
	}
	if q.From == "" || q.To == "" {
		return q, invalidQuery("from and to", "are required, as dates written YYYY-MM-DD")
	}
	if !paged {
		return q, nil
	}
	if q.Cursor, err = singleQuery(r, "cursor"); err != nil {
		return q, err
	}
	q.Limit, err = queryLimit(r)
	return q, err
}

// serveList is the handler every paged report shares.
func serveList[T, B any](paged func(context.Context, usecases.KPIQuery) (usecases.KPIPage[T], error), body func(T) B) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q, err := reportQuery(r, true)
		if err != nil {
			writeError(w, r, err)
			return
		}
		page, err := paged(r.Context(), q)
		if err != nil {
			writeError(w, r, err)
			return
		}
		out := reportPageBody[B]{Items: make([]B, 0, len(page.Items)), NextCursor: page.NextCursor}
		for _, it := range page.Items {
			out.Items = append(out.Items, body(it))
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func (s *ReportsServer) handleCoverage(w http.ResponseWriter, r *http.Request) {
	serveList(s.Reports.Coverage, toCoverageRowBody)(w, r)
}

func (s *ReportsServer) handleStability(w http.ResponseWriter, r *http.Request) {
	serveList(s.Reports.Stability, toStabilityRowBody)(w, r)
}

func (s *ReportsServer) handleAdherence(w http.ResponseWriter, r *http.Request) {
	serveList(s.Reports.Adherence, toAdherenceRowBody)(w, r)
}

func (s *ReportsServer) handleFlex(w http.ResponseWriter, r *http.Request) {
	serveList(s.Reports.Flex, toFlexRowBody)(w, r)
}

func (s *ReportsServer) handleOvertimeDays(w http.ResponseWriter, r *http.Request) {
	serveList(s.Reports.OvertimeDays, toOvertimeDayBody)(w, r)
}

func (s *ReportsServer) handleOvertimeWeeks(w http.ResponseWriter, r *http.Request) {
	serveList(s.Reports.OvertimeWeeks, toOvertimeWeekBody)(w, r)
}

func (s *ReportsServer) handleSummary(w http.ResponseWriter, r *http.Request) {
	q, err := reportQuery(r, false)
	if err != nil {
		writeError(w, r, err)
		return
	}
	sum, err := s.Reports.Summary(r.Context(), q)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toSummaryBody(sum))
}

func (s *ReportsServer) handleFreshness(w http.ResponseWriter, r *http.Request) {
	if name := unknownParam(r); name != "" {
		writeError(w, r, errUnknownQuery(name))
		return
	}
	f, err := s.Reports.Freshness(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toFreshnessBody(f))
}
