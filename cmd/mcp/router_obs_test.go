package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTheRouterLogsNoPathAndRecoversPanics(t *testing.T) {
	logs := &bytes.Buffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	h := newRouter(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("ASSOC-SECRET") }), "test")
	get := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}
	if code := get("/healthz"); code != http.StatusOK || logs.Len() != 0 {
		t.Fatalf("healthz = %d, logs %q", code, logs.String())
	}
	if code := get("/mcp/ASSOC-SECRET"); code != http.StatusInternalServerError {
		t.Fatalf("status = %d", code)
	}
	if text := logs.String(); strings.Contains(text, "ASSOC-SECRET") || !strings.Contains(text, "handler panicked") || !strings.Contains(text, `"request_id"`) {
		t.Errorf("logs = %s", text)
	}
}
