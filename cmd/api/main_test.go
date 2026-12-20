package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthzIsLivenessOnly(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200", rec.Code)
	}
}

func TestUnknownPathIsNotFound(t *testing.T) {
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /nope = %d, want 404", rec.Code)
	}
}

func TestListenAddrDefaultsAndOverrides(t *testing.T) {
	t.Setenv("HTTP_ADDR", "")
	if got := listenAddr(); got != ":8080" {
		t.Fatalf("default listen address = %q, want :8080", got)
	}
	t.Setenv("HTTP_ADDR", ":9090")
	if got := listenAddr(); got != ":9090" {
		t.Fatalf("listen address = %q, want :9090", got)
	}
}
