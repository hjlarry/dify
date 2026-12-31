package retention

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (h History) CleanMessages(ctx context.Context) (Result, error) {
	return h.clean(ctx, commercial.MessageHistory, nil)
}

func purgeMessages(ctx context.Context, q *sqlc.Queries, ids []string) error {
	n, err := q.PurgeExpiredMessages(ctx, ids)
	if err == nil && n != int64(len(ids)) {
		return errors.New("message cleanup lost a locked row")
	}
	return err
}
