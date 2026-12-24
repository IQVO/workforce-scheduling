// Schema and metadata evals for the MCP tool surface: the governance tests police the charter's counting and naming rules;
// these go one level deeper. They prove every advertised tool's input schema is a resolvable, constraining JSON Schema (the
// thing a model host feeds a model), that every parameter carries a description, and that no tool name of this server is
// taken by another server of the fleet (a host mounts several of them together).
package mcp_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// schemaOf parses the InputSchema of a wire-listed tool into the SDK's jsonschema type, as a host would receive it.
func schemaOf(t *testing.T, raw any) *jsonschema.Schema {
	t.Helper()
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal input schema: %v", err)
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(encoded, &s); err != nil {
		t.Fatalf("input schema is not valid JSON Schema (%v): %s", err, encoded)
	}
	return &s
}

func hasType(s *jsonschema.Schema, typ string) bool {
	if s.Type == typ {
		return true
	}
	for _, t := range s.Types {
		if t == typ {
			return true
		}
	}
	return false
}

// validInstanceFor builds a schema-shaped arguments object from a tool's properties.
func validInstanceFor(s *jsonschema.Schema) map[string]any {
	instance := map[string]any{}
	for name, prop := range s.Properties {
		switch {
		case hasType(prop, "string"):
			instance[name] = "probe"
		case hasType(prop, "integer"):
			instance[name] = 1
		case hasType(prop, "boolean"):
			instance[name] = true
		case hasType(prop, "object"):
			instance[name] = map[string]any{"agent": "probe"}
		default:
			instance[name] = nil
		}
	}
	return instance
}

// For every tool: the input schema resolves, a schema-shaped object validates, and a wrong-typed value is REJECTED: the
// schema constrains what a model may send, it does not only decorate it.
func TestEval_InputSchemasResolveAndConstrain(t *testing.T) {
	for _, tool := range wireTools(t) {
		t.Run(tool.Name, func(t *testing.T) {
			s := schemaOf(t, tool.InputSchema)
			if !hasType(s, "object") {
				t.Fatalf("input schema type = %q, want object", s.Type)
			}
			resolved, err := s.Resolve(nil)
			if err != nil {
				t.Fatalf("input schema does not resolve: %v", err)
			}
			if valid := validInstanceFor(s); resolved.Validate(valid) != nil {
				t.Fatalf("the schema rejects its own shape of arguments %v: %v", valid, resolved.Validate(valid))
			}
			if name := firstStringProperty(s); name != "" && resolved.Validate(map[string]any{name: float64(42)}) == nil {
				t.Fatalf("the schema accepts a number for %q: it does not constrain model input", name)
			}
			if resolved.Validate(map[string]any{"colour": "red"}) == nil {
				t.Fatal("the schema accepts an unknown argument")
			}
		})
	}
}

// firstStringProperty is the name of a string property of s (the first by name), or "" when it has none.
func firstStringProperty(s *jsonschema.Schema) string {
	best := ""
	for name, prop := range s.Properties {
		if hasType(prop, "string") && (best == "" || name < best) {
			best = name
		}
	}
	return best
}

// Every property carries a description, and every required parameter is declared: the descriptions are the model's UI.
func TestEval_ParametersAreDescribed(t *testing.T) {
	for _, tool := range wireTools(t) {
		s := schemaOf(t, tool.InputSchema)
		for name, prop := range s.Properties {
			if strings.TrimSpace(prop.Description) == "" {
				t.Errorf("tool %q: parameter %q has no description", tool.Name, name)
			}
		}
		for _, name := range s.Required {
			if _, ok := s.Properties[name]; !ok {
				t.Errorf("tool %q: required parameter %q is not declared in properties", tool.Name, name)
			}
		}
	}
}

// Every tool declares an output schema, so a host can validate and render what it gets.
func TestEval_EveryToolDeclaresItsOutputSchema(t *testing.T) {
	for _, tool := range wireTools(t) {
		if tool.OutputSchema == nil {
			t.Errorf("tool %q declares no output schema", tool.Name)
			continue
		}
		if _, err := schemaOf(t, tool.OutputSchema).Resolve(nil); err != nil {
			t.Errorf("tool %q: output schema does not resolve: %v", tool.Name, err)
		}
	}
}

// fleetRepos is the fixed set of warehouse-systems MCP servers the snapshot may name. Anything else is a typo or stale.
var fleetRepos = map[string]bool{
	"facility-layout": true, "fulfillment-execution": true, "inventory-storage": true, "labor-performance": true,
	"order-management": true, "process-path-management": true, "wes-work-planning": true, "workforce-management": true,
	"workforce-scheduling": true,
}

// ownersOf reads testdata/fleet_tool_snapshot.golden (the federated registry of every tool every fleet MCP server
// exposes, one "<repo>\t<tool>" per line) into tool -> repo, refusing a name two servers expose.
func ownersOf(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "fleet_tool_snapshot.golden"))
	if err != nil {
		t.Fatalf("read fleet snapshot: %v", err)
	}
	owner := map[string]string{}
	for n, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		repo, tool, ok := strings.Cut(line, "\t")
		if !ok || strings.Contains(tool, "\t") {
			t.Fatalf("fleet snapshot line %d is not <repo>\\t<tool>: %q", n+1, line)
		}
		if !fleetRepos[repo] {
			t.Fatalf("fleet snapshot names unknown repo %q (line %d)", repo, n+1)
		}
		if other, clash := owner[tool]; clash {
			t.Fatalf("tool %q is exposed by both %s and %s: tool names must be globally unique across the fleet", tool, other, repo)
		}
		owner[tool] = repo
	}
	return owner
}

// This server's registry is in the snapshot under workforce-scheduling, and no other server of the fleet uses a name of it.
func TestEval_FleetToolNamesAreGloballyUnique(t *testing.T) {
	owner := ownersOf(t)
	advertised := map[string]bool{}
	for _, tool := range wireTools(t) {
		advertised[tool.Name] = true
		if repo, ok := owner[tool.Name]; !ok {
			t.Errorf("tool %q is advertised but missing from fleet_tool_snapshot.golden: append it under workforce-scheduling", tool.Name)
		} else if repo != "workforce-scheduling" {
			t.Errorf("tool %q is advertised here but the fleet snapshot credits %s", tool.Name, repo)
		}
	}
	for tool, repo := range owner {
		if repo == "workforce-scheduling" && !advertised[tool] {
			t.Errorf("the fleet snapshot lists %q under workforce-scheduling but this server does not advertise it", tool)
		}
	}
}

// The snapshot is the federation of the whole fleet, and the names that are most likely to clash with a sibling are ours.
func TestEval_FleetSnapshotFederatesTheWholeFleet(t *testing.T) {
	owner := ownersOf(t)
	if len(owner) < 50 {
		t.Fatalf("the snapshot holds %d tools; it is the federation of the whole fleet", len(owner))
	}
	for _, name := range []string{"get_coverage", "get_work_rules"} {
		if owner[name] != "workforce-scheduling" {
			t.Errorf("%s is credited to %q", name, owner[name])
		}
	}
}
