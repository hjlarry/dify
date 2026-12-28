package engine

import (
	"context"
	"errors"
)

var errTimeLimit = errors.New("execution time limit exceeded")

type AbortError struct {
	Reason string
	Cause  error
}

func (e *AbortError) Error() string { return "Aborted: " + e.Reason }
func (e *AbortError) Unwrap() error { return e.Cause }

// Stop is the cause for an authorized run cancellation. The host owns
// authorization and calls the run's context.CancelCauseFunc with this error.
func Stop(reason string) error {
	return &AbortError{Reason: reason, Cause: context.Canceled}
}

func (r *run) overSteps() bool {
	return r.engine.MaxSteps > 0 && r.outcome.TotalSteps > r.engine.MaxSteps
}
