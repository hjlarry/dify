package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// A conversation may continue only at the same saved node, frame, binding
// and connection revision. Debug executions never consume production context.
func reserveExternalContext(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun, now time.Time) error {
	if v.Owner.Origin != "production" || v.Identity.Conversation == "" || v.Owner.App == nil {
		return nil
	}
	frame := v.Identity.Frame
	if frame == "root" {
		frame = ""
	}
	key, err := pyjson.CompactASCII(map[string]string{"tenant_id": v.Owner.Tenant, "app_id": *v.Owner.App, "conversation_id": v.Identity.Conversation,
		"node_id": v.Identity.Node, "binding_epoch": v.Identity.Epoch, "agent_id": v.Agent, "connection_revision_id": v.Revision, "frame_scope": frame})
	if err != nil {
		return err
	}
	slot := domain.ExternalDigest(key)
	err = tx.QueryRow(ctx, `INSERT INTO external_agent_context_slots AS s
  (key,tenant_id,app_id,conversation_id,node_id,agent_id,connection_revision_id,binding_epoch,frame_scope,reserved_invocation_id,unresolved,version,created_at,updated_at)
  SELECT $1,a.tenant_id,a.id,c.id,$5,$6,$7,$8,$9,$10,false,1,now(),now()
  FROM apps a JOIN conversations c ON c.app_id=a.id AND NOT c.is_deleted
  WHERE a.tenant_id=$2 AND a.id=$3 AND c.id=$4 AND (c.from_end_user_id=$11 OR c.from_account_id=$11)
   AND NOT EXISTS(SELECT FROM external_agent_data_tombstones t WHERE t.tenant_id=a.tenant_id AND t.owner_kind='conversation' AND t.owner_id=c.id::text)
  ON CONFLICT(key) DO UPDATE SET reserved_invocation_id=excluded.reserved_invocation_id,version=s.version+1,updated_at=now()
   WHERE s.tenant_id=excluded.tenant_id AND s.app_id=excluded.app_id AND s.conversation_id=excluded.conversation_id
    AND s.deleted_at IS NULL AND ((s.reserved_invocation_id IS NULL AND NOT s.unresolved) OR s.reserved_invocation_id=excluded.reserved_invocation_id)
  RETURNING coalesce(server_context_id,'')`, slot, v.Owner.Tenant, *v.Owner.App, v.Identity.Conversation, v.Identity.Node, v.Agent, v.Revision,
		v.Identity.Epoch, frame, v.ID, v.Owner.Actor).Scan(&v.Carried)
	if errors.Is(err, pgx.ErrNoRows) {
		v.End(now, "failed", "context_busy", "The External Agent conversation is busy or unavailable.")
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE external_agent_invocations SET context_slot_key=$3 WHERE tenant_id=$1 AND id=$2`, v.Owner.Tenant, v.ID, slot)
	return err
}

func settleExternalContext(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) error {
	if v.Owner.Origin != "production" || v.Identity.Conversation == "" || v.Owner.App == nil {
		return nil
	}
	complete := v.Submission == "rejected"
	switch v.Remote {
	case "completed", "failed", "rejected", "canceled":
		complete = true
	}
	_, err := tx.Exec(ctx, `UPDATE external_agent_context_slots s SET
  server_context_id=coalesce(nullif($4::text,''),s.server_context_id),unresolved=NOT $5,
  reserved_invocation_id=CASE WHEN $5 THEN NULL ELSE s.reserved_invocation_id END,version=s.version+1,updated_at=now()
  FROM external_agent_invocations i WHERE i.tenant_id=$1 AND i.id=$2 AND i.app_id=$3 AND s.key=i.context_slot_key
   AND s.tenant_id=i.tenant_id AND s.app_id=i.app_id AND s.reserved_invocation_id=i.id AND s.deleted_at IS NULL`,
		v.Owner.Tenant, v.ID, *v.Owner.App, v.Context, complete)
	return err
}

// An already queued business send or retry must not escape a stopped run.
func externalWorkflowActive(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) (bool, error) {
	if v.Identity.WorkflowRun == "" || v.Owner.App == nil {
		return true, nil
	}
	var active bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM workflow_runs WHERE tenant_id=$1 AND app_id=$2 AND id=$3
  AND status IN ('running','paused','scheduled') AND stop_requested_at IS NULL AND created_by=$4
  AND replace(created_by_role,'-','_')=$5)`, v.Owner.Tenant, *v.Owner.App, v.Identity.WorkflowRun, v.Owner.Actor, v.Owner.Role).Scan(&active)
	return active, err
}
