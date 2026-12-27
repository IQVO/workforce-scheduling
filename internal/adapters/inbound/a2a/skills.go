package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// tracerName is the OTel instrumentation scope of the skill spans, mirroring the MCP adapter's mcp.tool spans.
const tracerName = "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/a2a"

// Skill ids advertised on the Agent Card (see Card). They are a contract: renaming one breaks every delegating agent.
const (
	skillCoverageStatus   = "coverage_status"
	skillAttendanceStatus = "attendance_status"
)

// maxRequestBytes bounds the JSON of one skill request. The longest legitimate one is a few hundred bytes; anything larger is
// refused before it is decoded.
const maxRequestBytes = 8 << 10

// skillRequest is the wire contract of every skill call: the first message part carries (as a Data part, or a Text part
// holding the same JSON) the skill id and its arguments. Strict on purpose: an agent client is machine-to-machine, so unknown
// fields are rejected, never ignored. (Go's encoding/json matches field names case-insensitively, so "SITE" still reaches
// site; only genuinely unknown names are refused.)
type skillRequest struct {
	Skill     string          `json:"skill"`
	Arguments json.RawMessage `json:"arguments"`
}

// answer maps one incoming message to a skill and returns the agent's reply Message. It is the whole executor body: this is a
// message-only agent, so a skill run is exactly one request mapped to one answer (docs/adr/0022).
func answer(ctx context.Context, deps Deps, ec *a2asrv.ExecutorContext) a2a.Event {
	req, prob := parseSkillRequest(ec)

	// The skill id is client-chosen: only the advertised ones name a span.
	name := "unknown"
	if isSkill(req.Skill) {
		name = req.Skill
	}
	ctx, span := startSpan(ctx, name)
	defer span.End()
	if prob != nil {
		return fail(span, ec, "", prob)
	}
	dto, prob := run(ctx, deps, req)
	if prob != nil {
		return fail(span, ec, req.Skill, prob)
	}
	return reply(ec, envelope{Skill: req.Skill, Data: dto}, dto.Summary())
}

func isSkill(id string) bool { return id == skillCoverageStatus || id == skillAttendanceStatus }

// startSpan opens the span of one skill call: a2a.skill <id>, with the authority of the skill and the GenAI operation, as the
// fleet's agent telemetry names them. Nothing of the request goes on it.
func startSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	level := ""
	if isSkill(name) {
		level = authorityL1
	}
	return otel.Tracer(tracerName).Start(ctx, "a2a.skill "+name, trace.WithAttributes(
		attribute.String("a2a.skill", name),
		attribute.String("warehouse.authority", level),
		attribute.String("gen_ai.operation.name", "invoke_agent"),
		attribute.String("gen_ai.agent.name", agentName),
	))
}

// fail answers a problem. The span carries the slug (a bounded value), never the detail, which can repeat client content.
func fail(span trace.Span, ec *a2asrv.ExecutorContext, skill string, p *problem) a2a.Event {
	span.SetStatus(codes.Error, p.slug)
	span.SetAttributes(attribute.Int("a2a.problem.status", p.Status))
	return reply(ec, envelope{Skill: skill, Problem: p}, p.summary())
}

// run dispatches one validated request to its skill.
func run(ctx context.Context, deps Deps, req skillRequest) (skillDTO, *problem) {
	switch req.Skill {
	case skillCoverageStatus:
		data, p := deps.coverageStatus(ctx, req.Arguments)
		if p != nil {
			return skillDTO{}, p
		}
		return skillDTO{CoverageStatus: data.status, FlexOffer: data.offer, summary: data.summary}, nil
	case skillAttendanceStatus:
		data, p := deps.attendanceStatus(ctx, req.Arguments)
		if p != nil {
			return skillDTO{}, p
		}
		return skillDTO{AttendanceStatus: data.status, TimeOffRequest: data.request, summary: data.summary}, nil
	default:
		return skillDTO{}, problemUnknownSkill(req.Skill)
	}
}

// reply builds the agent Message for one skill run: a Data part carrying the structured envelope and a Text part carrying the
// one-line summary, bound to the caller's context (and task, when the client referenced one).
func reply(ec *a2asrv.ExecutorContext, env envelope, summary string) a2a.Event {
	return a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewDataPart(env), a2a.NewTextPart(summary))
}

// parseSkillRequest extracts the skillRequest from the message's first part. A Data part (or a Text part holding the same
// JSON object) is accepted; anything else is a request-shape problem, answered, not raised: a malformed delegation is a
// business answer for the calling agent, not a transport failure.
func parseSkillRequest(ec *a2asrv.ExecutorContext) (skillRequest, *problem) {
	msg := ec.Message
	if msg == nil || len(msg.Parts) == 0 {
		return skillRequest{}, problemMalformedRequest("the message carries no parts")
	}
	raw, err := partJSON(msg.Parts[0])
	if err != nil {
		return skillRequest{}, problemMalformedRequest("the first message part is not a skill request: " + err.Error())
	}
	if overLimit(raw) {
		return skillRequest{}, problemTooLarge()
	}
	var req skillRequest
	if err := decodeStrict(raw, &req); err != nil {
		return skillRequest{}, problemMalformedRequest("the skill request is not valid JSON of the form {skill, arguments}")
	}
	if req.Skill == "" {
		return skillRequest{}, problemMalformedRequest(`the skill request carries no "skill" field`)
	}
	return req, nil
}

// overLimit reports whether a skill request is larger than any legitimate one.
func overLimit(raw []byte) bool { return len(raw) > maxRequestBytes }

// partJSON renders one part's content as the JSON bytes of a skill request.
func partJSON(part *a2a.Part) ([]byte, error) {
	switch content := part.Content.(type) {
	case a2a.Data:
		return json.Marshal(content.Value)
	case a2a.Text:
		return []byte(string(content)), nil
	default:
		return nil, errors.New("expected a data part (or a text part holding the skill JSON)")
	}
}

// decodeStrict decodes one JSON document into dst, rejecting unknown fields and trailing data. Absent arguments decode as the
// empty object so each skill's own required-field checks produce the specific problem.
func decodeStrict(raw []byte, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON document")
	}
	return nil
}

// decodeArguments decodes the arguments of a skill and names the one that is wrong without repeating its value.
func decodeArguments(raw json.RawMessage, dst any) *problem {
	if err := decodeStrict(raw, dst); err != nil {
		return problemInvalidArgument(fmt.Sprintf("the arguments are not accepted: %s", argumentFault(err)))
	}
	return nil
}

// argumentFault is the fault of a decode error without the value that caused it.
func argumentFault(err error) string {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &typeErr) && typeErr.Field != "":
		return "argument " + typeErr.Field + " has the wrong type"
	case errors.As(err, &typeErr):
		return "the arguments must be a JSON object"
	}
	const unknown = "json: unknown field "
	if msg := err.Error(); len(msg) > len(unknown) && msg[:len(unknown)] == unknown {
		return "unknown argument " + msg[len(unknown):]
	}
	return "the arguments are not one JSON object"
}
