package usecase

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// Re-read persisted outcomes after a process exit between the business
// commit and trace capture. Agent batches and business outcomes may arrive
// in either order. Only a committed outcome can supply the outer spans.
func (w TraceWorker) recoverTerminals(ctx context.Context) error {
	pending, err := w.Queue.PendingTraceTerminals(ctx)
	if err != nil {
		return err
	}
	var group errgroup.Group
	group.SetLimit(max(1, w.Parallelism))
	for _, snap := range pending {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error {
			tree, code, err := readTerminal(ctx, w.Queue, snap, terminalCheck{now: time.Now().UTC(), wait: w.Wait})
			if errors.Is(err, domain.ErrTracePayload) {
				code, err = "business_terminal_recovery_failed", nil
			}
			if err != nil {
				tree = domain.TraceTree{}
			}
			// Rotate even transient failures so an unavailable object cannot starve
			// later runs. The store compares the observed version before failing.
			return errors.Join(err, w.Queue.StoreTraceTerminal(ctx, snap, tree, code))
		})
	}
	return group.Wait()
}

type terminalCheck struct {
	now             time.Time
	wait            time.Duration
	direct          bool
	outcome, answer string
}

func readTerminal(ctx context.Context, store domain.TraceTerminals, snap domain.TraceSnapshot, check terminalCheck) (domain.TraceTree, string, error) {
	var tree domain.TraceTree
	var err error
	switch snap.Kind {
	case "message":
		m, e := store.TraceMessageRecord(ctx, snap)
		if errors.Is(e, domain.ErrTraceSource) {
			return tree, "tracing_source_not_found", nil
		}
		if e != nil {
			return tree, "", e
		}
		if check.direct {
			m.Message = m.RuntimeTerminal(check.outcome, check.answer, check.now)
		} else if due, code := m.Progress.Due(check.now, check.wait); !due {
			return tree, code, nil
		}
		tree, err = snap.MessageTree(m.Message)
	case "workflow":
		data, e := store.TraceWorkflowRecord(ctx, snap)
		if errors.Is(e, domain.ErrTraceSource) {
			return tree, "", nil
		}
		if e != nil {
			return tree, "", e
		}
		if !data.TraceDue(check.now, check.direct) {
			return tree, "", nil
		}
		tree, err = snap.WorkflowTree(data)
	case "node":
		n, e := store.TracePreviewRecord(ctx, snap)
		if errors.Is(e, domain.ErrTraceSource) {
			return tree, "", nil
		}
		if e != nil {
			return tree, "", e
		}
		switch n.Status {
		case "running", "pending", "paused":
			return tree, "", nil
		}
		tree, err = snap.PreviewTree(n)
	default:
		return tree, "tracing_terminal_not_supported", nil
	}
	return tree, "", err
}
