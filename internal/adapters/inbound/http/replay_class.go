package http

// replayClass is what the Idempotency-Key middleware does with the answer of a problem type
// (docs/idempotency-replay-classes.md). It is declared on the entry of the problem catalogue; the
// middleware reads it and holds no list of slugs and no status range beyond 2xx and 5xx.
type replayClass uint8

const (
	// replayUnset is the zero value: no class. No catalogue entry may have it; an answer the
	// catalogue does not know (an unmapped 5xx) has it and is released like RETRYABLE.
	replayUnset replayClass = iota
	// replayFinal: the answer cannot change for this request. It is stored under the key and
	// replayed; the handler's writes roll back.
	replayFinal
	// replayOutcome: the command committed state and then refused, and the refusal must be
	// remembered. The writes commit together with the stored answer. No entry uses it today.
	replayOutcome
	// replayRetryable: nothing was committed and the answer depends on state that can change.
	// Nothing is stored and the key is free again.
	replayRetryable
)

func (c replayClass) String() string {
	switch c {
	case replayUnset:
		return "UNSET"
	case replayFinal:
		return "FINAL"
	case replayOutcome:
		return "OUTCOME"
	case replayRetryable:
		return "RETRYABLE"
	}
	return "UNSET"
}

// replayMarker is implemented by the middleware's capturing writer: writeError tells it the class
// of the problem it is about to write.
type replayMarker interface{ MarkReplay(replayClass) }
