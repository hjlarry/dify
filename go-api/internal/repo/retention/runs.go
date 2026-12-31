package retention

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// CleanWorkflowRuns retains messages, including those linked to an expired run.
func (h History) CleanWorkflowRuns(ctx context.Context) (Result, error) {
	return h.clean(ctx, commercial.WorkflowHistory)
}

func purgeRuns(ctx context.Context, q *sqlc.Queries, ids []string) error {
	n, err := q.PurgeExpiredRuns(ctx, ids)
	if err == nil && n != int64(len(ids)) {
		return errors.New("workflow cleanup lost a locked run")
	}
	return err
}
