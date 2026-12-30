package repo

import (
	"bytes"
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

func encodeGuestContext(e domain.Execution) (*string, error) {
	if e.Connections == nil {
		return nil, nil
	}
	raw, err := json.Marshal(e.Connections)
	if err != nil {
		return nil, err
	}
	encoded := string(raw)
	return &encoded, nil
}

// The durable WorkflowRun is authoritative over the pause object on 1.21.1.
// An earlier object may predate the column and carry the only copy.
func (s Runs) LegacyGuestContext(ctx context.Context, o domain.RunOwner, embedded json.RawMessage) (*connection.Execution, error) {
	stored, err := sqlc.New(s.Pool).ReadRunGuestContext(ctx, sqlc.ReadRunGuestContextParams{Tenant: o.Tenant, App: o.App, Workflow: o.Workflow, RunID: o.Run, Visitor: o.User})
	if err != nil {
		return nil, noRow(err, domain.ErrPause)
	}
	raw := embedded
	if stored != nil {
		raw = []byte(*stored)
	}
	if stored == nil && (len(raw) == 0 || string(raw) == "null") {
		return nil, nil
	}
	var selected connection.Execution
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || d.Decode(&selected) != nil || !selected.ValidFor(o.Guest(), o.Workflow) {
		return nil, domain.ErrPause
	}
	return &selected, nil
}
