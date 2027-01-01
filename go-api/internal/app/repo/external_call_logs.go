package repo

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// A deterministic invocation UUID does not establish ownership. Match the
// retained execution to the admitted Call, its exact principal and epoch.
const matchedExternalCall = ` FROM agent_calls c
 JOIN agent_call_parent_runs p ON p.tenant_id=c.tenant_id AND p.id=c.parent_run_id AND p.root_run_id=c.root_run_id
 JOIN external_agent_invocations i ON i.tenant_id=c.tenant_id AND i.id=c.id AND i.origin='agent_call'
 AND i.app_id=p.app_id AND i.initiator_id=p.principal_id AND i.agent_id=c.target_id
 AND i.binding_epoch=c.context_id::text AND i.connection_revision_id::text=c.snapshot_id
 AND i.runtime_snapshot->'scope'->>'actor_role'=p.principal_kind
 WHERE c.tenant_id=$1 AND c.target_kind='external' AND c.execution_ref=c.id::text
 AND EXISTS(SELECT FROM apps a WHERE a.id=i.app_id AND a.tenant_id=i.tenant_id)
 AND ` + liveExternalInvocation

// The caller supplies only IDs authorized through the selected log branch.
// A reported total is independent of whether trace content was requested.
func (s *Store) ExternalCallTotals(ctx context.Context, tenant string, ids []string) (map[string]int64, error) {
	rows, err := s.Pool.Query(ctx, `SELECT u.invocation_id::text,u.total_tokens FROM external_agent_trace_usage_summaries u
 WHERE u.tenant_id=$1 AND u.invocation_id IN (SELECT i.id`+matchedExternalCall+`
 AND i.id=ANY($2::text[]::uuid[]) AND coalesce(least(i.test_expires_at,i.retention_expires_at)>now(),true))`, tenant, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var id string
		var tokens int64
		if err = rows.Scan(&id, &tokens); err != nil {
			return nil, err
		}
		out[id] = tokens
	}
	return out, rows.Err()
}

func (s *Store) ExternalCallTrace(ctx context.Context, sc domain.Scope, id, key string) (record domain.ExternalTraceRecord, raw domain.View, err error) {
	err = pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var enabled, capture, expired bool
		err := tx.QueryRow(ctx, `SELECT i.tracing_enabled,coalesce(i.job_config->'agent_call_trace_capture_content'='true'::jsonb,false),
 coalesce(least(i.test_expires_at,i.retention_expires_at)<=now(),false)`+matchedExternalCall+`
 AND c.id=$2 AND c.target_id=$3 AND EXISTS (SELECT FROM external_agent_heads h WHERE h.tenant_id=c.tenant_id AND h.agent_id=c.target_id AND h.deleted_at IS NULL)`, sc.Tenant, id, sc.Agent).Scan(&enabled, &capture, &expired)
		if err != nil {
			return externalNotFound(err)
		}
		if expired {
			return domain.ErrExternalGone
		}
		if key != "" {
			if !enabled || !capture {
				return domain.ErrForbidden
			}
			var data domain.View
			if err = tx.QueryRow(ctx, `SELECT raw_data FROM external_agent_trace_steps WHERE tenant_id=$1 AND invocation_id=$2 AND step_key=$3`, sc.Tenant, id, key).Scan(&data); err != nil {
				return externalNotFound(err)
			}
			raw = domain.View{"data": data}
			return nil
		}
		if !enabled {
			record = domain.ExternalTraceRecord{State: "not_requested", Diagnostics: []string{}}
			return nil
		}
		record, err = externalTraceRecord(ctx, tx, sc.Tenant, id, false)
		if err == nil && !capture {
			for i := range record.Rows {
				record.Rows[i].Error = nil
			}
		}
		return err
	})
	return
}
