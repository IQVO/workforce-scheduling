package http_test

import (
	"os"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	inboundhttp "github.com/claudioed/workforce-scheduling/internal/adapters/inbound/http"
)

type specDoc struct {
	Paths map[string]map[string]struct {
		OperationID string `yaml:"operationId"`
	} `yaml:"paths"`
	Components struct {
		Schemas map[string]any `yaml:"schemas"`
	} `yaml:"components"`
}

func loadSpec(t *testing.T) specDoc {
	t.Helper()
	raw, err := os.ReadFile("../../../../apis/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var d specDoc
	if err := yaml.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// Every operation of the spec has a route and every route has an operation: same method, same path
// and the same operationId.
func TestRoutesAndSpecAgree(t *testing.T) {
	spec := map[string]string{} // "METHOD /path" -> operationId
	for path, item := range loadSpec(t).Paths {
		for method, op := range item {
			spec[strings.ToUpper(method)+" "+path] = op.OperationID
		}
	}
	code := map[string]string{}
	for _, op := range inboundhttp.Operations() {
		code[op.Method+" "+op.Pattern] = op.ID
	}
	if keys(spec) != keys(code) {
		t.Fatalf("spec and router disagree:\nspec:   %s\nrouter: %s", keys(spec), keys(code))
	}
	for k, id := range spec {
		if id == "" || code[k] != id {
			t.Errorf("%s: spec operationId %q, router %q", k, id, code[k])
		}
	}
}

func keys(m map[string]string) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, "\n        ")
}

// Every slug of the catalogue is documented in the spec text of the responses that can answer it.
func TestEveryProblemSlugIsNamedInTheSpec(t *testing.T) {
	raw, err := os.ReadFile("../../../../apis/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, e := range inboundhttp.Catalogue() {
		if !strings.Contains(text, "`"+e.Slug+"`") {
			t.Errorf("the spec never names the problem type %q", e.Slug)
		}
	}
	for _, slug := range []string{"idempotency-key-required", "idempotency-key-invalid", "idempotency-key-reused", "temporarily-unavailable", "internal-error", "dependency-unavailable"} {
		if !strings.Contains(text, "`"+slug+"`") {
			t.Errorf("the spec never names the problem type %q", slug)
		}
	}
}

// The catalogue gives every entry a class and a unique slug, and 4xx/5xx statuses only.
func TestEveryCatalogueEntryDeclaresAReplayClass(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range inboundhttp.Catalogue() {
		if e.Class != "FINAL" && e.Class != "OUTCOME" && e.Class != "RETRYABLE" {
			t.Errorf("%s has class %q", e.Slug, e.Class)
		}
		// changed because: the profile has its own sentinel for "nothing to change", answered with the same slug (and its own
		// title) as the shift's.
		if seen[e.Slug] && e.Slug != "not-found" && e.Slug != "no-change" {
			t.Errorf("slug %q appears twice", e.Slug)
		}
		seen[e.Slug] = true
		if e.Status < 400 || e.Status >= 500 {
			t.Errorf("%s has status %d", e.Slug, e.Status)
		}
	}
}
