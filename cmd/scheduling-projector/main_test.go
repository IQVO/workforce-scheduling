package main

import (
	"context"
	"strings"
	"testing"
)

// The process refuses to start on an incomplete environment, before it opens a connection or a listener, and says what is missing.
func TestRunRefusesAnIncompleteEnvironment(t *testing.T) {
	bound := false
	err := runWith(context.Background(), env(map[string]string{"ADMIN_ADDR": "127.0.0.1:0"}), func(string) { bound = true })
	if err == nil || bound {
		t.Fatalf("runWith = %v (listener bound: %v), want a refusal before anything starts", err, bound)
	}
	for _, name := range []string{"ANALYTICS_DATABASE_URL", "KAFKA_BROKERS", "ANALYTICS_CONSUMER_GROUP"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the refusal does not name %s: %v", name, err)
		}
	}
}

func TestALoggedErrorHasNoLineBreaks(t *testing.T) {
	if got := boundLine("a\r\nb\nc"); strings.ContainsAny(got, "\r\n") || got != "abc" {
		t.Errorf("boundLine = %q", got)
	}
}
