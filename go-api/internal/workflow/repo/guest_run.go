package repo

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/repo/guestaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Persisted selections must agree with the queued work, including a resume
// after another worker has taken over. Revoked guest access fails the run.
func (s Runs) ValidateGuestRun(ctx context.Context, e domain.Execution) error {
	o := e.Owner
	if e.Connections == nil || !e.Valid() {
		return domain.ErrRunConflict
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		raw, err := q.ReadRunGuestContext(ctx, sqlc.ReadRunGuestContextParams{Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, RunID: o.Run, Visitor: o.User})
		if err != nil {
			return noRow(err, domain.ErrRunConflict)
		}
		var stored connection.Execution
		if raw == nil || json.Unmarshal([]byte(*raw), &stored) != nil || !reflect.DeepEqual(&stored, e.Connections) {
			return domain.ErrRunConflict
		}
		if err = guestaccess.Lock(ctx, q, stored); err != nil {
			return err
		}
		if o.Conversation != "" {
			_, err = q.LockGuestConversation(ctx, sqlc.LockGuestConversationParams{App: o.App, Visitor: o.User, Conversation: o.Conversation})
			if err != nil {
				return noRow(err, connection.ErrConversation)
			}
		}
		return nil
	})
}
