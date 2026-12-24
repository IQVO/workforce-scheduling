package mcp_test

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The one resource maps one to one to a read tool: the same answer as get_coverage, and the prompt reads no data.
func TestTheCoverageResourceIsTheAnswerOfGetCoverage(t *testing.T) {
	r := seeded(t)
	list, err := r.session.ListResourceTemplates(context.Background(), nil)
	must(t, err)
	if len(list.ResourceTemplates) != 1 || list.ResourceTemplates[0].URITemplate != "coverage://{scheduled_shift_id}/{path_id}" {
		t.Fatalf("resource templates = %+v, want the one coverage template", list.ResourceTemplates)
	}
	uri := "coverage://" + r.shifts["mon"] + "/PICK"
	read, err := r.session.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: uri})
	must(t, err)
	if len(read.Contents) != 1 || read.Contents[0].MIMEType != "application/json" || read.Contents[0].URI != uri {
		t.Fatalf("contents = %+v", read.Contents)
	}
	want := r.ok("get_coverage", map[string]any{"scheduled_shift_id": r.shifts["mon"], "path_id": "PICK"})
	if !equalJSON(mustDecode(t, read.Contents[0].Text), want) {
		t.Fatalf("resource %s\nget_coverage %v", read.Contents[0].Text, want)
	}
}

func TestTheCoverageResourceRefusesWhatItCannotReadAndNeverDefaults(t *testing.T) {
	r := seeded(t)
	for name, uri := range map[string]string{
		"another scheme": "staffing://x/y", "no path": "coverage://" + r.shifts["mon"], "empty path": "coverage://" + r.shifts["mon"] + "/",
		"empty shift": "coverage:///PICK", "too many segments": "coverage://a/b/c", "not an id": "coverage://nope/PICK",
		"no such row": "coverage://0194f3c2-7b1a-7c3e-8a5d-1234567890ab/PICK",
	} {
		if _, err := r.session.ReadResource(context.Background(), &sdk.ReadResourceParams{URI: uri}); err == nil {
			t.Errorf("%s: %s was read", name, uri)
		}
	}
}

func TestTheWorkflowPromptSaysWhenToStop(t *testing.T) {
	r := newRig(t)
	list, err := r.session.ListPrompts(context.Background(), nil)
	must(t, err)
	if len(list.Prompts) != 1 || list.Prompts[0].Name != "review_roster_before_publishing" || list.Prompts[0].Description == "" {
		t.Fatalf("prompts = %+v", list.Prompts)
	}
	got, err := r.session.GetPrompt(context.Background(), &sdk.GetPromptParams{Name: "review_roster_before_publishing"})
	must(t, err)
	body := got.Messages[0].Content.(*sdk.TextContent).Text
	for _, phrase := range []string{"human", "idempotency_key", "initiated_by", "schedule-not-publishable", "list_coverage", "no tool to assign"} {
		if !strings.Contains(body, phrase) {
			t.Errorf("the SOP does not mention %q", phrase)
		}
	}
	// Every tool the SOP names exists.
	for _, tool := range []string{"get_work_schedule", "get_work_rules", "list_coverage", "get_coverage", "publish_work_schedule"} {
		if !strings.Contains(body, tool) || wantTools[tool] == "" {
			t.Errorf("the SOP names %s, which is not a tool of this server", tool)
		}
	}
}
