package a2a

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// The executor's guard for a message with nothing in it: the SDK refuses one at the protocol layer, but the executor answers it
// in band if one ever reaches it.
func TestAMessageWithNothingInItIsAMalformedRequest(t *testing.T) {
	for name, msg := range map[string]*a2a.Message{"no message": nil, "no parts": a2a.NewMessage(a2a.MessageRoleUser)} {
		t.Run(name, func(t *testing.T) {
			_, p := parseSkillRequest(&a2asrv.ExecutorContext{Message: msg})
			if p == nil || p.slug != "malformed-skill-request" || p.Status != 400 {
				t.Fatalf("problem = %+v", p)
			}
		})
	}
}
