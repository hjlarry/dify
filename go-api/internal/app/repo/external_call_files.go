package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func publishExternalCallFiles(ctx context.Context, tx pgx.Tx, c *domain.ExternalCommand) error {
	v := c.Run
	if len(c.Files) == 0 || v.Owner.Origin != "agent_call" || v.Remote != "completed" || v.Submission != "accepted" || v.State != "succeeded" {
		return nil
	}
	var slots []byte
	err := tx.QueryRow(ctx, `SELECT c.output_file_slots FROM agent_calls c
 JOIN agent_call_parent_runs p ON p.tenant_id=c.tenant_id AND p.id=c.parent_run_id
 JOIN go_agent_call_jobs j ON j.tenant_id=c.tenant_id AND j.call_id=c.id
 WHERE c.tenant_id=$1 AND c.id=$2 AND c.target_id=$3 AND c.target_kind='external'
 AND c.snapshot_id=$4 AND c.execution_ref=c.id::text AND c.dispatch_token IS NOT NULL
 AND c.context_id=$5 AND c.parent_run_id=$6 AND c.stop_requested_at IS NULL AND c.terminal_at IS NULL
 AND p.app_id=$7 AND p.principal_id=$8 AND p.principal_kind=$9 AND p.closed_at IS NULL AND p.output_sealed_at IS NULL
 FOR UPDATE OF c`, v.Owner.Tenant, v.ID, v.Agent, v.Revision, v.Identity.Frame, v.Identity.ID, v.Owner.App, v.Owner.Actor, v.Owner.Role).Scan(&slots)
	if errors.Is(err, pgx.ErrNoRows) {
		v.End(time.Now().UTC(), "failed", "external_file_handoff_unconfirmed", "The file recipient is no longer active.")
		return nil
	}
	if err != nil {
		return err
	}
	q := sqlc.New(tx)
	for _, f := range c.Files {
		rows, err := q.CreateCallToolFile(ctx, sqlc.CreateCallToolFileParams{
			FileID: f.ID, Actor: v.Owner.Actor, Tenant: v.Owner.Tenant, Conversation: v.Identity.Conversation,
			ObjectKey: f.Key, Media: f.Media, Name: f.Name, Size: f.Size, Native: v.ID, SourceUrl: f.Origin})
		if err != nil {
			return err
		}
		if rows != 1 {
			return domain.ErrExternalConflict
		}
		_, err = q.PublishCallFile(ctx, sqlc.PublishCallFileParams{Tenant: v.Owner.Tenant, CallID: v.ID, FileID: f.ID, Native: v.ID, ObjectKey: f.Key})
		if err != nil {
			return err
		}
		if f.Slot != nil {
			next, err := f.Slot.Bind(slots, f.ID)
			if err != nil {
				return err
			}
			if next != nil {
				slots = next
			}
		}
	}
	if len(slots) > 0 {
		n, err := q.StoreCallSlots(ctx, sqlc.StoreCallSlotsParams{Tenant: v.Owner.Tenant, CallID: v.ID, Slots: slots})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrExternalConflict
		}
	}
	return nil
}

// A late worker can lose its lease after writing a private object. On an
// uncertain commit, delete only after confirming no matching DB receipt.
func (s *Store) discardExternalCallFiles(ctx context.Context, c *domain.ExternalCommand) {
	if s.Objects == nil {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, f := range c.Files {
		var kept bool
		err := s.Pool.QueryRow(cleanup, `SELECT EXISTS(SELECT FROM tool_files WHERE tenant_id=$1 AND id=$2 AND file_key=$3)`, c.Run.Owner.Tenant, f.ID, f.Key).Scan(&kept)
		if err == nil && !kept {
			_ = s.Objects.Remove(cleanup, f.Key)
		}
	}
}
