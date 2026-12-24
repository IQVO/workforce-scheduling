// Agentic Standard v2: every MCP tool declares exactly one authority level. A tool that forgets, or that changes state
// while claiming a read level, fails the build. The test lists the tools over the REAL Streamable HTTP handler with
// every optional port wired.
package mcp_test

import (
	"fmt"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// authorityKey is the pinned tools/list _meta key.
const authorityKey = "com.warehouse/authority"

// authorityOf returns the level a tool declares and whether it is a valid level string (L1..L4).
func authorityOf(tool *sdk.Tool) (string, bool) {
	level, ok := tool.Meta[authorityKey].(string)
	if !ok {
		return "", false
	}
	switch level {
	case "L1", "L2", "L3", "L4":
		return level, true
	}
	return level, false
}

// authorityViolation returns why tool breaks the authority rule, or "". L4 is a valid level; no ADR of this context grants
// it, so a write is L3.
func authorityViolation(tool *sdk.Tool) string {
	level, ok := authorityOf(tool)
	if !ok {
		return fmt.Sprintf("must declare exactly one authority level L1..L4 in Meta[%q], got %v", authorityKey, tool.Meta[authorityKey])
	}
	readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
	switch {
	case !readOnly && level != "L3":
		return fmt.Sprintf("has ReadOnlyHint=false so it must be L3 (L4 is forbidden here), got %s", level)
	case readOnly && level != "L1" && level != "L2":
		return fmt.Sprintf("is read-only so it must be L1 or L2, got %s", level)
	}
	return ""
}

func TestEveryAgentToolDeclaresAuthority(t *testing.T) {
	tools := wireTools(t)
	if len(tools) == 0 {
		t.Fatal("no tools listed; the sensor is looking at nothing")
	}
	for _, tool := range tools {
		if v := authorityViolation(tool); v != "" {
			t.Errorf("tool %q %s", tool.Name, v)
		}
	}
}

// The sensor can fail: a missing declaration, a bad value, an L4 write and a write declared read-level are all rejected,
// and well-formed tools are accepted.
func TestAuthoritySensorFailsOnBadTools(t *testing.T) {
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	rw := &sdk.ToolAnnotations{ReadOnlyHint: false}
	cases := []struct {
		name string
		tool *sdk.Tool
		bad  bool
	}{
		{"read L1", &sdk.Tool{Annotations: ro, Meta: sdk.Meta{authorityKey: "L1"}}, false},
		{"read L2", &sdk.Tool{Annotations: ro, Meta: sdk.Meta{authorityKey: "L2"}}, false},
		{"write L3", &sdk.Tool{Annotations: rw, Meta: sdk.Meta{authorityKey: "L3"}}, false},
		{"missing", &sdk.Tool{Annotations: ro}, true},
		{"unknown level", &sdk.Tool{Annotations: ro, Meta: sdk.Meta{authorityKey: "L5"}}, true},
		{"non-string", &sdk.Tool{Annotations: ro, Meta: sdk.Meta{authorityKey: 1}}, true},
		{"write L4", &sdk.Tool{Annotations: rw, Meta: sdk.Meta{authorityKey: "L4"}}, true},
		{"write L1", &sdk.Tool{Annotations: rw, Meta: sdk.Meta{authorityKey: "L1"}}, true},
		{"read L3", &sdk.Tool{Annotations: ro, Meta: sdk.Meta{authorityKey: "L3"}}, true},
		{"no annotations is a write", &sdk.Tool{Meta: sdk.Meta{authorityKey: "L1"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := authorityViolation(tc.tool) != ""; got != tc.bad {
				t.Fatalf("violation=%v, want %v", got, tc.bad)
			}
		})
	}
}
