package mcp

// replayClass is what the idempotency guard of the write tool does with the refusal of a problem type: the classes of
// the REST adapter, with the same value for the same slug (replay_class_internal_test.go holds the two catalogues to
// each other; docs/idempotency-replay-classes.md). OUTCOME is not here: it is for a command that commits state and then
// refuses, and publish_work_schedule can answer none.
type replayClass uint8

const (
	// replayUnset is the zero value: no class. No catalogue entry may have it; an error outside the catalogue has it
	// and is released like RETRYABLE.
	replayUnset replayClass = iota
	// replayFinal: the answer cannot change for this call. The refusal is stored under the key and replayed; the
	// tool's writes roll back.
	replayFinal
	// replayRetryable: nothing was committed and the answer depends on state that can change. Nothing is stored and
	// the key is free again.
	replayRetryable
)
