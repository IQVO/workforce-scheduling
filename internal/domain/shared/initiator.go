package shared

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Via names the agent surface a state change arrived through. The adapter that received the call stamps it; a
// caller never supplies it, so it cannot be spoofed by an argument.
type Via string

// ViaMCP marks a call received on the MCP inbound adapter.
const ViaMCP Via = "mcp"

// MaxInitiatorAgentLength is the longest agent id, in characters after trimming.
const MaxInitiatorAgentLength = 128

// ErrInvalidInitiator is returned when an Initiator cannot be built: an unknown surface, or an agent id that is blank,
// too long, not valid UTF-8 or holds a character that is not printable (a control, a zero-width or direction character, a
// line separator, a space other than the ASCII one).
var ErrInvalidInitiator = errors.New("initiator must name a known surface and an agent of 1..128 printable characters of valid UTF-8")

// Initiator records that an agent, and not a person at the REST API, caused a state change, and which agent. The zero
// Initiator means "not agent-initiated" (REST, internal callers) and is never published. It is a value object: it is
// immutable and compared by value. The agent id is a free label the caller supplies; it carries no authority and
// nothing in this context decides anything from it.
type Initiator struct {
	via   Via
	agent string
}

// NewInitiator builds the Initiator of a call that arrived through via. The agent id is trimmed.
func NewInitiator(via Via, agent string) (Initiator, error) {
	agent = strings.TrimSpace(agent)
	if via != ViaMCP || !validAgent(agent) {
		return Initiator{}, ErrInvalidInitiator
	}
	return Initiator{via: via, agent: agent}, nil
}

func validAgent(agent string) bool {
	if agent == "" || utf8.RuneCountInString(agent) > MaxInitiatorAgentLength {
		return false
	}
	// The label goes onto an event other contexts read and log: only printable characters are allowed (letters, digits,
	// marks, punctuation, symbols and the ASCII space, which Go counts as printable), so no control, format (zero-width,
	// bidi override), line or paragraph separator or non-ASCII space can hide or reorder it. U+FFFD is what undecodable
	// bytes become, and a range over a string yields it for every invalid byte: so this loop also refuses a label that
	// is not valid UTF-8.
	for _, r := range agent {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// IsZero reports whether the change was not agent-initiated.
func (i Initiator) IsZero() bool { return i == Initiator{} }

// Via returns the surface the call arrived through ("" for the zero Initiator).
func (i Initiator) Via() Via { return i.via }

// Agent returns the id of the calling agent ("" for the zero Initiator).
func (i Initiator) Agent() string { return i.agent }
