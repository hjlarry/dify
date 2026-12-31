package retention

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// CleanWorkflowRuns retains messages, including those linked to an expired run.
func (h History) CleanWorkflowRuns(ctx context.Context) (Result, error) {
	return h.clean(ctx, commercial.WorkflowHistory, nil)
}

type RunCounts sqlc.InspectExpiredRunsRow

func (c *RunCounts) add(batch RunCounts) {
	c.Runs += batch.Runs
	c.NodeExecutions += batch.NodeExecutions
	c.Offloads += batch.Offloads
	c.AppLogs += batch.AppLogs
	c.TriggerLogs += batch.TriggerLogs
	c.Pauses += batch.Pauses
	c.PauseReasons += batch.PauseReasons
}

func purgeRuns(ctx context.Context, q *sqlc.Queries, ids []string, dry bool) (RunCounts, error) {
	if dry {
		n, err := q.InspectExpiredRuns(ctx, ids)
		return RunCounts(n), err
	}
	n, err := q.PurgeExpiredRuns(ctx, ids)
	if err == nil && n.Runs != int64(len(ids)) {
		return RunCounts{}, errors.New("workflow cleanup lost a locked run")
	}
	return RunCounts(n), err
}

// The operator-selected precise job has no Cloud plan filter in 1.21.1.
// Keep this opt-in path distinct from the free-plan cleanup entrypoint.
type runLogScope struct{ ids []string }

func (h History) CleanRunLogs(ctx context.Context, workflows []string) (Result, error) {
	scope := &runLogScope{}
	for _, raw := range workflows {
		id, err := uuid.Parse(raw)
		if err != nil {
			return Result{}, errors.New("invalid workflow ID for log cleanup")
		}
		scope.ids = append(scope.ids, id.String())
	}
	return h.clean(ctx, commercial.WorkflowHistory, scope)
}

func purgeRunMessages(ctx context.Context, q *sqlc.Queries, runs []string) error {
	conversations, err := q.LockRunConversations(ctx, runs)
	if err != nil {
		return err
	}
	messages, err := q.LockRunMessages(ctx, runs)
	if err != nil || len(messages) == 0 {
		return err
	}
	if err = purgeMessages(ctx, q, messages); err != nil {
		return err
	}
	_, err = q.DeleteEmptyRunConversations(ctx, conversations)
	return err
}
