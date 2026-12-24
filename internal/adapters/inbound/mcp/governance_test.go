package mcp_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// update regenerates testdata/tool_registry.golden.json:
//
//	go test ./internal/adapters/inbound/mcp -run TestToolRegistryGolden -update
var update = flag.Bool("update", false, "rewrite the MCP tool registry golden file")

// wantTools is the curated tool set (docs/adr/0015) with the authority level each declares: thirteen reads and ONE write.
var wantTools = map[string]string{
	"get_scheduled_shift": "L1", "list_scheduled_shifts": "L1", "list_shift_patterns": "L1", "get_shift_pattern": "L1",
	"get_work_profile": "L1", "list_work_profiles": "L1", "get_work_rules": "L1", "list_work_rules": "L1",
	"get_work_schedule": "L1", "list_work_schedules": "L1", "get_coverage": "L1", "list_coverage": "L1", "list_unmatched_plans": "L1",
	"publish_work_schedule": "L3",
}

// maxTools is the tool budget. Raising it is a deliberate, reviewed act (an ADR 0015 amendment): TestToolSurface still
// pins the exact curated set.
const maxTools = 14

// writeVerbs are the verbs of a tool that changes state. The only write of this server is publish_work_schedule; a tool
// whose name starts with one of these (or with any verb that is not get or list) is a second write.
var writeVerbs = []string{"assign", "unassign", "open", "set", "define", "register", "grant", "revoke", "change", "cancel", "reschedule", "retire", "create", "declare", "update", "delete", "record", "schedule", "add", "remove"}

var (
	toolNaming = regexp.MustCompile(`^[a-z]+(_[a-z]+)+$`)
	argNaming  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	optionalRE = regexp.MustCompile(`(?i)\boptional\b`)
)

// secondWriteViolations names every tool that is not a get_ or list_ read and is not the one write.
func secondWriteViolations(tools []*sdk.Tool) []string {
	var out []string
	for _, tool := range tools {
		verb, _, _ := strings.Cut(tool.Name, "_")
		isRead := verb == "get" || verb == "list"
		switch {
		case tool.Name == "publish_work_schedule":
		case !isRead:
			out = append(out, tool.Name+": a verb that is neither get nor list is a write, and publish_work_schedule is the only one (docs/adr/0015)")
		case tool.Annotations == nil || !tool.Annotations.ReadOnlyHint:
			out = append(out, tool.Name+": a get or list tool that is not read-only is a write")
		}
	}
	return out
}

func inputProps(t *testing.T, tool *sdk.Tool) (props map[string]any, required map[string]bool, schema map[string]any) {
	t.Helper()
	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("tool %q input schema: %v", tool.Name, err)
	}
	props, _ = schema["properties"].(map[string]any)
	required = map[string]bool{}
	if req, ok := schema["required"].([]any); ok {
		for _, n := range req {
			required[n.(string)] = true
		}
	}
	return props, required, schema
}

// The governance charter's mechanical gate: the advertised tool set is exactly the curated one, within the budget,
// snake_case verb_noun, described, annotated, tagged with ONE authority level that matches its read/write nature, and
// every argument is documented, optional ones as optional, with unknown arguments refused.
func TestToolSurface(t *testing.T) {
	tools := wireTools(t)
	if len(tools) > maxTools {
		t.Fatalf("advertised %d tools, over the budget of %d", len(tools), maxTools)
	}
	var names, want []string
	for _, tool := range tools {
		names = append(names, tool.Name)
		checkToolMetadata(t, tool)
		checkToolArguments(t, tool)
	}
	for n := range wantTools {
		want = append(want, n)
	}
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("advertised tools %v, want exactly %v", names, want)
	}
	for _, v := range secondWriteViolations(tools) {
		t.Error(v)
	}
}

func checkToolMetadata(t *testing.T, tool *sdk.Tool) {
	t.Helper()
	if !toolNaming.MatchString(tool.Name) {
		t.Errorf("tool %q is not snake_case verb_noun", tool.Name)
	}
	if strings.TrimSpace(tool.Description) == "" {
		t.Errorf("tool %q has no description", tool.Name)
	}
	level, _ := tool.Meta[authorityKey].(string)
	if level != wantTools[tool.Name] {
		t.Errorf("tool %q authority = %q, want %q", tool.Name, level, wantTools[tool.Name])
	}
	if tool.Annotations == nil {
		t.Errorf("tool %q has no annotations", tool.Name)
		return
	}
	if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
		t.Errorf("tool %q is not annotated closed-world", tool.Name)
	}
	switch level {
	case "L1", "L2":
		if !tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
			t.Errorf("%s tool %q is not annotated read-only and idempotent", level, tool.Name)
		}
	case "L3":
		if tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint {
			t.Errorf("L3 tool %q: ReadOnlyHint %v IdempotentHint %v, want false and true", tool.Name, tool.Annotations.ReadOnlyHint, tool.Annotations.IdempotentHint)
		}
		if d := tool.Annotations.DestructiveHint; d == nil || *d {
			t.Errorf("L3 tool %q is not annotated non-destructive (a publication adds a fact and removes none)", tool.Name)
		}
	}
}

func checkToolArguments(t *testing.T, tool *sdk.Tool) {
	t.Helper()
	props, required, schema := inputProps(t, tool)
	if len(props) == 0 && !strings.HasPrefix(tool.Name, "list_") {
		t.Errorf("tool %q has no arguments in its schema", tool.Name)
	}
	if schema["additionalProperties"] != false {
		t.Errorf("tool %q accepts unknown arguments (additionalProperties = %v)", tool.Name, schema["additionalProperties"])
	}
	for arg, p := range props {
		if !argNaming.MatchString(arg) {
			t.Errorf("tool %q argument %q is not snake_case", tool.Name, arg)
		}
		desc, _ := p.(map[string]any)["description"].(string)
		if desc == "" {
			t.Errorf("tool %q argument %q has no description", tool.Name, arg)
		}
		if optionalRE.MatchString(desc) == required[arg] {
			t.Errorf("tool %q argument %q: required=%v but its description says optional=%v (%q)", tool.Name, arg, required[arg], optionalRE.MatchString(desc), desc)
		}
	}
	if tool.Name == "publish_work_schedule" {
		for _, must := range []string{"site", "from", "to", "idempotency_key"} {
			if !required[must] {
				t.Errorf("publish_work_schedule does not require %s", must)
			}
		}
		if _, ok := props["initiated_by"]; !ok || required["initiated_by"] {
			t.Errorf("initiated_by must be an optional argument: %v", props["initiated_by"])
		}
	}
}

// The sensors can fail: a second write verb, a read that is not read-only and the curated set are classified rightly.
func TestSecondWriteSensorFailsOnAWriteVerb(t *testing.T) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	good := []*sdk.Tool{{Name: "get_work_schedule", Annotations: ro}, {Name: "list_coverage", Annotations: ro}, {Name: "publish_work_schedule"}}
	if got := secondWriteViolations(good); len(got) != 0 {
		t.Fatalf("the curated set is flagged: %v", got)
	}
	for _, name := range []string{"assign_associate", "unassign_associate", "open_work_schedule", "set_work_rules", "register_work_profile", "grant_qualification", "cancel_scheduled_shift"} {
		if got := secondWriteViolations(append(good, &sdk.Tool{Name: name, Annotations: ro})); len(got) != 1 {
			t.Errorf("a tool named %s was not flagged: %v", name, got)
		}
	}
	if got := secondWriteViolations(append(good, &sdk.Tool{Name: "get_roster"})); len(got) != 1 {
		t.Errorf("a get tool that is not read-only was not flagged: %v", got)
	}
	for _, verb := range writeVerbs {
		if got := secondWriteViolations([]*sdk.Tool{{Name: verb + "_thing", Annotations: ro}}); len(got) != 1 {
			t.Errorf("the verb %s is not a write verb for the sensor", verb)
		}
	}
}

// TestToolRegistryGolden pins the whole advertised registry (names, descriptions, annotations, authority _meta, input AND
// output schemas) byte for byte, with every optional port wired, so any change to what an MCP client sees shows up as a
// reviewed golden diff and the golden is the complete surface.
func TestToolRegistryGolden(t *testing.T) {
	got, err := json.MarshalIndent(wireTools(t), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", "tool_registry.golden.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("the MCP tool registry drifted from %s; review the change and re-run with -update.\ngot:\n%s", path, got)
	}
	if !strings.Contains(string(want), authorityKey) {
		t.Fatal("the golden carries no _meta authority: it would pin nothing about the levels")
	}
}
