package shared_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/claudioed/workforce-scheduling/internal/domain/shared"
)

func TestTheZeroInitiatorIsNone(t *testing.T) {
	var none shared.Initiator
	if !none.IsZero() || none.Agent() != "" || none.Via() != "" {
		t.Fatalf("the zero initiator = %+v", none)
	}
}

func TestNewInitiator(t *testing.T) {
	got, err := shared.NewInitiator(shared.ViaMCP, "  planner-7 \t")
	if err != nil || got.IsZero() || got.Agent() != "planner-7" || got.Via() != shared.ViaMCP {
		t.Fatalf("NewInitiator(padded) = %+v, %v", got, err)
	}
	if got != mustInitiator(t, "planner-7") || got == mustInitiator(t, "planner-8") {
		t.Fatalf("initiators are values compared by agent: %+v", got)
	}
}

func mustInitiator(t *testing.T, agent string) shared.Initiator {
	t.Helper()
	i, err := shared.NewInitiator(shared.ViaMCP, agent)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestNewInitiatorBounds(t *testing.T) {
	for _, agent := range []string{"a", strings.Repeat("a", shared.MaxInitiatorAgentLength), strings.Repeat("é", shared.MaxInitiatorAgentLength), "agent:ops/1", "agent ops 1", "日本語-7", "e\u0301"} {
		if _, err := shared.NewInitiator(shared.ViaMCP, agent); err != nil {
			t.Errorf("NewInitiator(%q) = %v", agent, err)
		}
	}
	for name, agent := range map[string]string{
		"empty": "", "blank": " \t ", "too long": strings.Repeat("a", shared.MaxInitiatorAgentLength+1),
		"too long in characters": strings.Repeat("é", shared.MaxInitiatorAgentLength+1),
		"nul":                    "a\x00b", "newline": "a\nb", "carriage return": "a\rb", "invalid utf-8": "a\xffb",
		"zero-width space": "\u200b", "zero-width space inside": "a\u200bb", "bidi override": "a\u202eb",
		"line separator": "a\u2028b", "paragraph separator": "a\u2029b", "no-break space": "a\u00a0b", "ideographic space": "a\u3000b",
		"replacement character": "\ufffd", "replacement character inside": "a\ufffdb", "next line": "a\u0085b", "bom": "a\ufeffb",
	} {
		if _, err := shared.NewInitiator(shared.ViaMCP, agent); !errors.Is(err, shared.ErrInvalidInitiator) {
			t.Errorf("%s: NewInitiator(%q) error = %v, want ErrInvalidInitiator", name, agent, err)
		}
	}
}

func TestNewInitiatorRefusesAnUnknownSurface(t *testing.T) {
	for _, via := range []shared.Via{"", "rest", "MCP", "a2a"} {
		if _, err := shared.NewInitiator(via, "planner-7"); !errors.Is(err, shared.ErrInvalidInitiator) {
			t.Errorf("NewInitiator(via %q) error = %v, want ErrInvalidInitiator", via, err)
		}
	}
}
