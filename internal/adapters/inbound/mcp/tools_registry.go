package mcp

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
)

// tracerName is the OTel instrumentation scope of the tool spans.
const tracerName = "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/mcp"

// Deps is everything the MCP tools need, injected by the composition root. The use cases are the SAME ones the REST
// adapter calls; the adapter never constructs an outbound adapter itself. A field left nil leaves its tools out.
type Deps struct {
	// Calendar answers the reads of the shift patterns and the scheduled shifts.
	Calendar *usecases.Service
	// Profiles answers the reads of the work profiles.
	Profiles *usecases.ProfileService
	// Rules answers the reads of the work rules of a site.
	Rules *usecases.RulesService
	// Schedules answers the reads of the work schedules and runs the one write, the publication.
	Schedules *usecases.ScheduleService
	// Coverage answers the reads of the coverage read model.
	Coverage *usecases.CoverageService
	// Idempotency guards publish_work_schedule: the key is required and a retry returns the first answer, over the same
	// store the REST Idempotency-Key uses. Without it the write tool is not registered.
	Idempotency IdempotencyDeps
}

// replayMeta marks the result of a write answered from an earlier call with the same idempotency_key (the REST
// Idempotency-Replayed header).
var replayMeta = mcp.Meta{"com.warehouse/idempotency-replayed": true}

// registerTools adds the thirteen read tools (L1) and the one write tool (L3). Every annotations literal stays inline on
// its tool so the authority fitness sensor can prove ReadOnlyHint (internal/architecture).
func (d Deps) registerTools(server *mcp.Server) {
	d.registerCalendarTools(server)
	d.registerProfileTools(server)
	d.registerRulesTools(server)
	d.registerScheduleTools(server)
	d.registerCoverageTools(server)
}

// startSpan opens the span of one tool call: mcp.tool <name>, with the authority of the tool and the operation, as the
// fleet's agent telemetry names them.
func startSpan(ctx context.Context, tool *mcp.Tool) (context.Context, trace.Span) {
	if opened, ok := ctx.Value(spanOpenedKey{}).(*bool); ok {
		*opened = true
	}
	level, _ := tool.Meta[authorityMetaKey].(string)
	return otel.Tracer(tracerName).Start(ctx, "mcp.tool "+tool.Name, trace.WithAttributes(
		attribute.String("mcp.tool.name", tool.Name),
		attribute.String("warehouse.authority", level),
		attribute.String("gen_ai.operation.name", "execute_tool"),
	))
}

// spanOpenedKey carries the flag a handler sets when it opens its span.
type spanOpenedKey struct{}

// traceRefusedCalls gives a tool call the SDK refused before its handler (an unknown tool, arguments outside the
// schema) a span too. The name and the error text are the caller's, so neither is recorded.
func traceRefusedCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "tools/call" {
			return next(ctx, method, req)
		}
		opened, start := false, time.Now()
		res, err := next(context.WithValue(ctx, spanOpenedKey{}, &opened), method, req)
		if !opened {
			_, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool refused", trace.WithTimestamp(start),
				trace.WithAttributes(attribute.String("gen_ai.operation.name", "execute_tool")))
			span.SetStatus(codes.Error, "invalid-request")
			span.End()
		}
		return res, err
	}
}

// refuse is the tool result of a failed call and marks the span with the slug of the problem (a bounded value).
func refuse(span trace.Span, err error) *mcp.CallToolResult {
	res, te := failed(trace.ContextWithSpan(context.Background(), span), err)
	span.SetStatus(codes.Error, te.slug)
	return res
}

// addRead registers one read tool: a span per call, and a handler error answered as an isError result (never a transport
// failure) that carries the slug of its REST problem.
func addRead[In, Out any](server *mcp.Server, tool *mcp.Tool, handle func(context.Context, In) (Out, error)) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		ctx, span := startSpan(ctx, tool)
		defer span.End()
		out, err := handle(ctx, in)
		if err != nil {
			var zero Out
			return refuse(span, err), zero, nil
		}
		return nil, out, nil
	})
}
