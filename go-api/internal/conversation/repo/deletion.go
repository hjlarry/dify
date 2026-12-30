package repo

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type Deletion struct {
	Tenant, App, Conversation, Token string
}

func (s Store) RecoverDeletions(ctx context.Context, batch int32) error {
	_, err := sqlc.New(s.Pool).RecoverConversationDeletions(ctx, batch)
	return err
}

func (s Store) ClaimDeletion(ctx context.Context) (*Deletion, error) {
	token := uuid.NewString()
	row, err := sqlc.New(s.Pool).ClaimConversationDeletion(ctx, token)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Deletion{Tenant: row.Tenant, App: row.App, Conversation: row.Conversation, Token: token}, nil
}

func (s Store) FinishDeletion(ctx context.Context, d Deletion, done bool) error {
	q := sqlc.New(s.Pool)
	var n int64
	var err error
	if done {
		n, err = q.FinishConversationDeletion(ctx, sqlc.FinishConversationDeletionParams{Conversation: d.Conversation, Token: d.Token})
	} else {
		n, err = q.RetryConversationDeletion(ctx, sqlc.RetryConversationDeletionParams{Conversation: d.Conversation, Token: d.Token})
	}
	if err == nil && n != 1 {
		return domain.ErrChanged
	}
	return err
}

type FormUploads interface {
	DetachFormUploads(context.Context, pgx.Tx, string, string, []string) ([]string, error)
}

func (d Deletion) stopActiveTasks(ctx context.Context, q *sqlc.Queries) (bool, error) {
	n, err := q.StopDeletedMessageTasks(ctx, sqlc.StopDeletedMessageTasksParams{Tenant: d.Tenant, App: d.App, Conversation: d.Conversation})
	if err != nil {
		return false, err
	}
	ids, err := q.DeletedConversationJobs(ctx, sqlc.DeletedConversationJobsParams{Tenant: d.Tenant, App: d.App, Conversation: d.Conversation})
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, err = q.SignalExecutionStop(ctx, sqlc.SignalExecutionStopParams{Tenant: d.Tenant, App: d.App, RunID: id}); err != nil {
			return false, err
		}
		if err = q.WakeStoppedExecution(ctx, sqlc.WakeStoppedExecutionParams{Tenant: d.Tenant, App: d.App, RunID: id}); err != nil {
			return false, err
		}
	}
	return n > 0 || len(ids) > 0, nil
}

func (d Deletion) deleteForms(ctx context.Context, q *sqlc.Queries) ([]string, error) {
	// Publish takes shared owner locks. Acquire the same rows in order before
	// enumerating links so an upload cannot slip behind the final scan.
	ids, err := q.LockConversationForms(ctx, sqlc.LockConversationFormsParams{Tenant: d.Tenant, App: d.App, Conversation: d.Conversation})
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	if err = q.LockConversationRecipients(ctx, ids); err != nil {
		return nil, err
	}
	if err = q.LockConversationUploadTokens(ctx, ids); err != nil {
		return nil, err
	}
	return q.DeleteConversationForms(ctx, sqlc.DeleteConversationFormsParams{Tenant: d.Tenant, App: d.App, Forms: ids})
}

func (d Deletion) detach(ctx context.Context, tx pgx.Tx, uploads FormUploads) ([]string, error) {
	q := sqlc.New(tx)
	if err := q.DeleteConversationMessages(ctx, sqlc.DeleteConversationMessagesParams{App: d.App, Conversation: d.Conversation}); err != nil {
		return nil, err
	}
	files, err := d.deleteForms(ctx, q)
	if err != nil {
		return nil, err
	}
	keys, err := q.DetachConversationTools(ctx, sqlc.DetachConversationToolsParams{Tenant: d.Tenant, Conversation: d.Conversation})
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if !d.OwnsObject(key) || !strings.HasPrefix(key, "tools/") {
			return nil, domain.ErrInvalid
		}
	}
	n, err := q.RemoveDeletedConversation(ctx, sqlc.RemoveDeletedConversationParams{Tenant: d.Tenant, App: d.App, Conversation: d.Conversation})
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, domain.ErrChanged
	}
	if len(files) > 0 {
		orphaned, err := uploads.DetachFormUploads(ctx, tx, d.Tenant, d.App, files)
		if err != nil {
			return nil, err
		}
		keys = append(keys, orphaned...)
	}
	return keys, nil
}

func (d Deletion) OwnsObject(key string) bool {
	return d.Tenant != "" && path.Clean(key) == key && !strings.Contains(key, "\\") &&
		(strings.HasPrefix(key, "tools/"+d.Tenant+"/") || strings.HasPrefix(key, "upload_files/"+d.Tenant+"/"))
}

// DetachDeletion commits the exact storage keys before making any destructive
// storage call. An empty array acknowledges a restored or already removed
// conversation. A NULL array still needs a database pass.
func (s Store) DetachDeletion(ctx context.Context, d Deletion, uploads FormUploads) ([]string, error) {
	var keys []string
	var busy bool
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		job, err := q.LockConversationDeletion(ctx, sqlc.LockConversationDeletionParams{Tenant: d.Tenant, App: d.App, Conversation: d.Conversation, Token: d.Token})
		if err != nil {
			return noRow(err, domain.ErrChanged)
		}
		if job.Detached {
			keys = job.ObjectKeys
			return nil
		}
		removed, err := q.LockConversationOwner(ctx, sqlc.LockConversationOwnerParams{Tenant: d.Tenant, App: d.App, Conversation: d.Conversation})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if removed {
			busy, err = d.stopActiveTasks(ctx, q)
			if err != nil || busy {
				return err
			}
			keys, err = d.detach(ctx, tx, uploads)
			if err != nil {
				return err
			}
		}
		if keys == nil {
			keys = []string{}
		}
		n, err := q.StageConversationObjects(ctx, sqlc.StageConversationObjectsParams{Conversation: d.Conversation, Token: d.Token, ObjectKeys: keys})
		if err == nil && n != 1 {
			return domain.ErrChanged
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if busy {
		return nil, domain.ErrChanged
	}
	return keys, nil
}
