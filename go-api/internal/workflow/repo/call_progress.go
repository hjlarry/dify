package repo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (c lockedCall) progressLog(ctx context.Context, q *sqlc.Queries, prev sqlc.PreviousCallProgressRow) (domain.ProgressLog, error) {
	if log, ok := domain.ReadProgressLog(prev.LogPayload); ok {
		return log, nil
	}
	log := domain.NewProgressLog()
	args := sqlc.CallProgressHistoryParams{Tenant: c.parent.Tenant, CallID: c.row.ID.String(), Through: prev.Sequence}
	for args.AfterSeq < args.Through && log.Remaining > 0 {
		rows, err := q.CallProgressHistory(ctx, args)
		if err != nil {
			return log, err
		}
		if len(rows) == 0 {
			return domain.ProgressLog{}, nil
		}
		for _, r := range rows {
			log = log.Replay(r.LogPayload)
			args.AfterSeq = r.Sequence
			if log.Remaining == 0 {
				break
			}
		}
	}
	return log, nil
}

func (s Runs) AppendCallProgress(ctx context.Context, d domain.CallPermit, deltas []domain.CallDelta) error {
	if len(deltas) == 0 {
		return nil
	}
	for _, delta := range deltas {
		if !domain.CallText(delta.ID, 255-len(domain.ProgressPrefix)) {
			return domain.ErrCallText
		}
	}
	return s.withDispatch(ctx, d, func(q *sqlc.Queries, c lockedCall) error {
		if c.row.ExecutionRef == nil {
			return domain.CallError("native_execution_unavailable")
		}
		key := domain.ProgressPrefix + deltas[len(deltas)-1].ID
		prev, err := q.PreviousCallProgress(ctx, sqlc.PreviousCallProgressParams{Tenant: d.Parent.Tenant, CallID: d.ID, ExceptKey: key})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		fragment, ok := domain.CallProgress(deltas, strings.TrimPrefix(prev.MessageKey, domain.ProgressPrefix))
		if !ok {
			return nil
		}
		cursor, err := c.progressLog(ctx, q, prev)
		if err != nil {
			return err
		}
		log, err := json.Marshal(cursor.Add(fragment))
		if err != nil {
			return err
		}
		_, err = c.appendPost(ctx, q, domain.CallPost{Key: key, Kind: "progress", Payload: map[string]any{"text": fragment}}, log)
		return err
	})
}
