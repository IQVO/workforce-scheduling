// Over-the-wire protocol conformance evals against the real Streamable HTTP handler: the handshake, the shape of the errors
// a host gets for an unknown tool, a wrong-typed or stray argument, and the scripted scenarios a supervising agent runs.
package mcp_test

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEvalConformance_InitializeHandshake(t *testing.T) {
	session := wireSession(t, newRig(t).deps)
	init := session.InitializeResult()
	if init == nil || init.ServerInfo.Name != "workforce-scheduling-mcp" {
		t.Fatalf("initialize result = %+v", init)
	}
	for _, phrase := range []string{"publish_work_schedule", "idempotency_key", "get_work_schedule", "outbox", "relay"} {
		if !strings.Contains(init.Instructions, phrase) {
			t.Errorf("the instructions do not mention %q: %q", phrase, init.Instructions)
		}
	}
}

// A success of the write means "committed and queued in the outbox", not "announced": the description of the tool says so,
// so a model does not read a success as a delivered event.
func TestEvalConformance_ThePublishDescriptionSaysASuccessIsQueuedNotDelivered(t *testing.T) {
	for _, tool := range wireTools(t) {
		if tool.Name != "publish_work_schedule" {
			continue
		}
		for _, phrase := range []string{"committed", "outbox", "relay"} {
			if !strings.Contains(tool.Description, phrase) {
				t.Errorf("the description of publish_work_schedule does not mention %q: %q", phrase, tool.Description)
			}
		}
		return
	}
	t.Fatal("publish_work_schedule is not advertised")
}

func TestEvalConformance_AnUnknownToolIsAProtocolError(t *testing.T) {
	session := wireSession(t, newRig(t).deps)
	if _, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "assign_associate", Arguments: map[string]any{}}); err == nil {
		t.Fatal("a tool the server never advertised was called")
	}
}

// A wrong-typed argument and a stray one are refused loudly: either a protocol error or a tool error, never a success.
func TestEvalConformance_BadArgumentsAreRefusedNeverCoerced(t *testing.T) {
	session := wireSession(t, newRig(t).deps)
	for name, args := range map[string]map[string]any{
		"a number for a string": {"site": 42},
		"a stray argument":      {"site": "WH1", "model_chatter": "I think WH1 needs more heads"},
		"a string for a number": {"limit": "ten"},
	} {
		res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "list_work_rules", Arguments: args})
		if err == nil && !res.IsError {
			t.Errorf("%s was accepted: %v", name, res.StructuredContent)
		}
	}
}

func TestEvalConformance_AnUnknownResourceAndPromptAreRefused(t *testing.T) {
	session := wireSession(t, newRig(t).deps)
	if _, err := session.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: "coverage://nope"}); err == nil {
		t.Error("an unknown resource was read")
	}
	if _, err := session.GetPrompt(context.Background(), &sdk.GetPromptParams{Name: "no_such_prompt"}); err == nil {
		t.Error("an unknown prompt was served")
	}
}

// Over the wire the structured answer and its text fallback carry the same JSON, and a read tool names no _meta replay.
func TestEvalConformance_TheTextFallbackIsTheStructuredAnswer(t *testing.T) {
	r := newRig(t)
	r.seed()
	session := wireSession(t, r.deps)
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: "get_work_rules", Arguments: map[string]any{"site": "WH1"}})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	if !equalJSON(mustDecode(t, text(res)), structured(t, res)) {
		t.Fatalf("text %s differs from structured %v", text(res), res.StructuredContent)
	}
	if _, has := res.Meta[replayedKey]; has {
		t.Fatalf("a read carries a replay marker: %v", res.Meta)
	}
}
