package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

const retainedExternal = ` (` + liveExternalInvocation + `)
 AND (i.app_id IS NULL OR EXISTS (SELECT FROM apps a WHERE a.id=i.app_id AND a.tenant_id=i.tenant_id))
 AND coalesce(least(i.test_expires_at,i.retention_expires_at)>now(),true)`

func (s *Store) ExternalTraceOwner(ctx context.Context, tenant, id string) (domain.ExternalOwnerRef, error) {
	o := domain.ExternalOwnerRef{ID: id, Tenant: tenant}
	if uuid.Validate(id) != nil {
		return o, domain.ErrAgentMissing
	}
	var expired bool
	err := s.Pool.QueryRow(ctx, `SELECT i.agent_id::text,coalesce(i.initiator_id::text,''),coalesce(i.app_id::text,''),i.origin,
 coalesce(least(i.test_expires_at,i.retention_expires_at)<=now(),false)
 FROM external_agent_invocations i WHERE i.tenant_id=$1 AND i.id=$2 AND `+liveExternalInvocation+`
 AND (i.app_id IS NULL OR EXISTS(SELECT FROM apps a WHERE a.id=i.app_id AND a.tenant_id=i.tenant_id))`, tenant, id).Scan(&o.Agent, &o.Actor, &o.App, &o.Origin, &expired)
	if err != nil {
		return o, externalNotFound(err)
	}
	if expired {
		return o, domain.ErrExternalGone
	}
	return o, nil
}

type traceRowReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Read revision and page metadata in one snapshot. Opening a trace does
// not load raw inputs, outputs, request payloads or provider credentials.
func externalTraceRecord(ctx context.Context, q traceRowReader, tenant, id string, raw bool) (domain.ExternalTraceRecord, error) {
	var v domain.ExternalTraceRecord
	err := q.QueryRow(ctx, `SELECT CASE WHEN r.state='collecting' AND i.ended_at IS NOT NULL THEN 'not_returned'
 ELSE coalesce(r.state, CASE WHEN NOT i.tracing_enabled THEN 'not_requested' WHEN i.ended_at IS NULL THEN 'collecting' ELSE 'not_returned' END) END,
 coalesce(r.revision,0),coalesce(r.targets_frozen,false),coalesce(r.payload_bytes,0),coalesce(r.diagnostics,'[]'),
 coalesce((SELECT jsonb_agg(jsonb_build_object('key',s.step_key,'trace_path',s.trace_path,
 'trace_id',s.remote_trace_id,'step_id',s.remote_step_id,'parent_step_id',s.parent_step_id,'kind',s.kind,'name',s.name,
 'started_at',s.started_at AT TIME ZONE 'UTC','ended_at',s.ended_at AT TIME ZONE 'UTC','status',s.status,'error',s.error,
 'total_tokens',s.total_tokens,'payload_hash',s.payload_hash,'raw_data',CASE WHEN $3 THEN s.raw_data END)
 ORDER BY ARRAY(SELECT jsonb_array_elements_text(s.trace_path)),s.started_at NULLS LAST,s.id)
 FROM external_agent_trace_steps s WHERE s.tenant_id=i.tenant_id AND s.invocation_id=i.id),'[]')
 FROM external_agent_invocations i LEFT JOIN external_agent_trace_records r ON r.tenant_id=i.tenant_id AND r.invocation_id=i.id
 WHERE i.tenant_id=$1 AND i.id=$2 AND `+retainedExternal, tenant, id, raw).Scan(&v.State, &v.Revision, &v.Frozen, &v.Bytes, &v.Diagnostics, &v.Rows)
	if err != nil {
		return v, externalNotFound(err)
	}
	domain.ResolveExternalParents(v.Rows)
	return v, nil
}

func (s *Store) ExternalTraceSnapshot(ctx context.Context, o domain.ExternalOwnerRef) (domain.ExternalTraceRecord, error) {
	return externalTraceRecord(ctx, s.Pool, o.Tenant, o.ID, false)
}

func (s *Store) ExternalRawStep(ctx context.Context, o domain.ExternalOwnerRef, key string) (domain.View, error) {
	var data domain.View
	err := s.Pool.QueryRow(ctx, `SELECT s.raw_data FROM external_agent_invocations i
 JOIN external_agent_trace_steps s ON s.tenant_id=i.tenant_id AND s.invocation_id=i.id
 WHERE i.tenant_id=$1 AND i.id=$2 AND s.step_key=$3 AND `+retainedExternal, o.Tenant, o.ID, key).Scan(&data)
	return domain.View{"data": data}, externalNotFound(err)
}

func (s *Store) ExternalTraceDeliveries(ctx context.Context, o domain.ExternalOwnerRef) ([]domain.View, error) {
	var result []domain.View
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(jsonb_agg(jsonb_build_object('id',d.id,'target_kind',d.target_kind,'target_id',d.target_id,
 'provider',d.provider,'config_revision',d.config_revision,'payload_revision',d.payload_revision,
 'state',regexp_replace(d.state,'^go_',''),'attempts',d.attempts,'error_code',d.error_code,'trace_url',d.trace_url) ORDER BY d.created_at,d.id),'[]')
 FROM external_agent_invocations i JOIN external_agent_trace_deliveries d ON d.invocation_id=i.id AND d.tenant_id=i.tenant_id
 WHERE i.tenant_id=$1 AND i.id=$2 AND `+retainedExternal, o.Tenant, o.ID).Scan(&result)
	return result, err
}

func (s *Store) ExternalTraceCapture(ctx context.Context, o domain.ExternalOwnerRef) (domain.View, error) {
	var result domain.View
	err := s.Pool.QueryRow(ctx, `SELECT jsonb_build_object('invocation_id',i.id,'targets_frozen',coalesce(r.targets_frozen,false),
 'targets',coalesce((SELECT jsonb_agg(jsonb_build_object('target_kind',t.target_kind,'target_id',t.target_id,'provider',t.provider,
 'config_revision',t.config_revision,'capture_content',t.capture_content,'capture_policy',t.capture_policy,
 'status',CASE WHEN d.id IS NULL THEN 'pending' WHEN d.attrs->>'dify.external.capture.version'='1' THEN d.attrs->>'dify.external.capture.status'
 WHEN t.capture_content THEN 'unknown' ELSE 'metadata_only' END,
 'reasons',CASE WHEN d.id IS NULL THEN '[]'::jsonb ELSE coalesce(d.attrs->'dify.external.capture.reasons','["legacy_snapshot_unavailable"]'::jsonb) END,
 'delivery_state',regexp_replace(d.state,'^go_',''),'payload_revision',d.payload_revision) ORDER BY t.target_kind,t.provider)
 FROM external_agent_trace_targets t LEFT JOIN LATERAL (SELECT x.id,x.state,x.payload_revision,x.trace_payload#>'{spans,0,attributes}' AS attrs
 FROM external_agent_trace_deliveries x WHERE x.tenant_id=t.tenant_id AND x.invocation_id=t.invocation_id AND x.target_kind=t.target_kind
 AND x.target_id=t.target_id AND x.provider=t.provider AND x.config_revision=t.config_revision ORDER BY x.payload_revision DESC LIMIT 1) d ON true
 WHERE t.tenant_id=i.tenant_id AND t.invocation_id=i.id),'[]'))
 FROM external_agent_invocations i LEFT JOIN external_agent_trace_records r ON r.tenant_id=i.tenant_id AND r.invocation_id=i.id
 WHERE i.tenant_id=$1 AND i.id=$2 AND i.app_id=$3 AND `+retainedExternal, o.Tenant, o.ID, o.App).Scan(&result)
	return result, externalNotFound(err)
}

func (s *Store) RetryExternalDelivery(ctx context.Context, o domain.ExternalOwnerRef, id string, ack bool) error {
	if uuid.Validate(id) != nil {
		return domain.ErrAgentMissing
	}
	var admitted bool
	err := s.Pool.QueryRow(ctx, `WITH target AS (
 SELECT d.id,d.state FROM external_agent_invocations i JOIN external_agent_trace_deliveries d ON d.tenant_id=i.tenant_id AND d.invocation_id=i.id
 WHERE i.tenant_id=$1 AND i.id=$2 AND d.id=$3 AND `+retainedExternal+` FOR UPDATE OF d
 ), updated AS (UPDATE external_agent_trace_deliveries d SET state='go_pending',error_code=NULL,lease_token=NULL,lease_until=NULL,
 next_attempt_at=now(),updated_at=now() FROM target t WHERE d.id=t.id AND (t.state='failed' OR t.state='uncertain' AND $4) RETURNING d.id)
 SELECT EXISTS(SELECT FROM updated) FROM target`, o.Tenant, o.ID, id, ack).Scan(&admitted)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrAgentMissing
	}
	if err == nil && !admitted {
		return domain.ErrExternalConflict
	}
	return err
}
