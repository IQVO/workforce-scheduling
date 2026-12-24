package mcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/workforce-scheduling/internal/application/usecases"
	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

// publishInput is the argument of publish_work_schedule. The attribution rules are the fleet's: the adapter sets the
// surface, the caller names itself, and the label grants nothing.
type publishInput struct {
	Site           string       `json:"site" jsonschema:"the site code (e.g. WH1) of the schedule to publish"`
	From           string       `json:"from" jsonschema:"the first day of the schedule period, YYYY-MM-DD"`
	To             string       `json:"to" jsonschema:"the last day of the schedule period, YYYY-MM-DD, inclusive"`
	IdempotencyKey string       `json:"idempotency_key" jsonschema:"required, 1 to 128 printable ASCII characters, unique per logical publication: a retry with the same key and arguments returns the first answer"`
	InitiatedBy    *initiatedBy `json:"initiated_by,omitempty" jsonschema:"optional attribution: the agent that publishes, recorded on the SchedulePublished event; it grants nothing"`
}

// initiatedBy names the calling agent.
type initiatedBy struct {
	Agent string `json:"agent" jsonschema:"the id of the calling agent, 1 to 128 characters"`
}

// initiatorOf is the Initiator of a call: the zero one when the caller named no agent, else this surface with that agent.
func initiatorOf(by *initiatedBy) (shared.Initiator, error) {
	if by == nil {
		return shared.Initiator{}, nil
	}
	return shared.NewInitiator(shared.ViaMCP, by.Agent)
}

// publishWorkSchedule runs PublishScheduleInitiatedBy, the use case behind POST .../publications, behind the idempotency
// guard: the key is checked, the attribution built, and one unit of work holds the publication, its events and the stored
// answer. The attribution is not part of the fingerprint, so the same publication retried by another agent id replays.
func (d Deps) publishWorkSchedule(ctx context.Context, in publishInput) (out scheduleOut, replayed bool, err error) {
	if err := checkKey(in.IdempotencyKey); err != nil {
		return out, false, err
	}
	by, err := initiatorOf(in.InitiatedBy)
	if err != nil {
		return out, false, err
	}
	ref := usecases.ScheduleRef{Site: in.Site, From: in.From, To: in.To}
	fp := fingerprint("publish_work_schedule", strings.TrimSpace(in.Site), in.From, in.To)
	return keyed(ctx, d.Idempotency, in.IdempotencyKey, fp, func(ctx context.Context) (scheduleOut, error) {
		v, err := d.Schedules.PublishScheduleInitiatedBy(ctx, ref, by)
		if err != nil {
			return scheduleOut{}, err
		}
		return toSchedule(v), nil
	})
}

// registerPublishTool adds the ONE write tool, when the idempotency guard is wired. It is L3: it changes state, raises
// SchedulePublished and one AssociateScheduled per assignment through the outbox, and a human approval sits between the
// proposal and the call. A second write verb in this package fails internal/adapters/inbound/mcp's governance test.
func (d Deps) registerPublishTool(server *mcp.Server) {
	if d.Idempotency.UoW == nil || d.Idempotency.Store == nil || d.Idempotency.Clock == nil {
		return
	}
	tool := &mcp.Tool{
		Name: "publish_work_schedule",
		Description: "Publish the work schedule of a site and period, all or nothing: every assignment is judged again against the facts of this moment (profiles, qualifications, availability, the calendar, the work rules and the other schedules), and a roster that breaks a rule is refused whole with schedule-not-publishable and the violations (at most 100, with violation_count for all of them): nothing changes and the key is free to retry. " +
			"A success raises SchedulePublished and one AssociateScheduled per assignment: it means the publication is committed and those events are queued in the outbox; they reach Kafka through the relay shortly after, so a success is not a delivery. Changes state (L3): call it only for a roster a human approved. idempotency_key is required: the same key and arguments return the first answer (the result is marked com.warehouse/idempotency-replayed), the same key with other arguments is idempotency-key-reused. " +
			"Pass initiated_by with your agent id so the event is attributable. Fails with work-schedule-not-found, schedule-already-published, schedule-not-publishable or invalid-period.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &notDestructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in publishInput) (*mcp.CallToolResult, scheduleOut, error) {
		ctx, span := startSpan(ctx, tool)
		defer span.End()
		out, replayed, err := d.publishWorkSchedule(ctx, in)
		if err != nil {
			res := refuse(span, err)
			if replayed {
				res.Meta = replayMeta
			}
			return res, scheduleOut{}, nil
		}
		if replayed {
			return &mcp.CallToolResult{Meta: replayMeta}, out, nil
		}
		return nil, out, nil
	})
}
