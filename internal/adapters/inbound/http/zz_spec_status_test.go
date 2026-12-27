package http_test

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// This file sorts last in the package on purpose: Go runs the tests of a package in file-name
// order, and this one reads what every test before it made the router answer.

type specResponses struct {
	Paths map[string]map[string]struct {
		Responses map[string]any `yaml:"responses"`
	} `yaml:"paths"`
}

// Every status the router answered for a route, in any test of the package, is declared in
// apis/openapi.yaml for that operation: a returned status the operation does not declare is a spec
// that lies. What the router answers before a route is chosen (an unknown path, a NUL in the path, a
// wrong method) has no operation and is declared by each operation's default response.
func TestEveryStatusTheRouterAnsweredIsDeclaredForItsOperation(t *testing.T) {
	raw, err := os.ReadFile("../../../../apis/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec specResponses
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	seenMu.Lock()
	defer seenMu.Unlock()
	var undeclared []string
	checked := 0
	for key := range seen {
		method, route, status := key[0], key[1], key[2]
		if route == "unmatched" || route == "" {
			continue
		}
		op, ok := spec.Paths[route][strings.ToLower(method)]
		if !ok {
			undeclared = append(undeclared, method+" "+route+" is not an operation of the spec")
			continue
		}
		checked++
		if _, declared := op.Responses[status]; !declared {
			undeclared = append(undeclared, method+" "+route+" answered "+status+", declared: "+declaredList(op.Responses))
		}
	}
	sort.Strings(undeclared)
	for _, u := range undeclared {
		t.Error(u)
	}
	if checked < 30 {
		t.Errorf("only %d (operation, status) pairs were observed; the tests before this one should have produced many more", checked)
	}
}

func declaredList(m map[string]any) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// An operation that takes a body declares the two refusals of the body, and one that takes none does not.
func TestOperationsWithABodyDeclare413And415(t *testing.T) {
	raw, err := os.ReadFile("../../../../apis/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string         `yaml:"operationId"`
			Body        any            `yaml:"requestBody"`
			Responses   map[string]any `yaml:"responses"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	withBody := 0
	for path, item := range spec.Paths {
		for method, op := range item {
			_, has413 := op.Responses[strconv.Itoa(413)]
			_, has415 := op.Responses[strconv.Itoa(415)]
			if (op.Body != nil) != (has413 && has415) || (op.Body == nil && (has413 || has415)) {
				t.Errorf("%s %s (%s): requestBody=%v 413=%v 415=%v", method, path, op.OperationID, op.Body != nil, has413, has415)
			}
			if op.Body != nil {
				withBody++
			}
		}
	}
	// changed because: the work profile adds four operations with a body (register, change the contract, grant, revoke),
	// and the work rules one more (set); the work schedules add three (open, assign, unassign: publish takes none).
	// changed because: requesting time off adds one operation with a body (the decisions take none): 15.
	// changed because: the flex offers add two operations with a body (open, accept: the withdrawal takes none): 17.
	if withBody != 17 {
		t.Errorf("%d operations take a body, want 17", withBody)
	}
}
