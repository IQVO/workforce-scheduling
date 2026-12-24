package mcp_test

import (
	"encoding/json"
	"testing"
)

func mustDecode(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("not a JSON object: %s", raw)
	}
	return m
}
