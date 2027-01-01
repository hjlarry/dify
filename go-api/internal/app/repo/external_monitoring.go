package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// Retention and deletion apply equally to lists, trace data and exports.
const liveExternalInvocation = ` i.deleted_at IS NULL AND NOT EXISTS (
 SELECT FROM external_agent_data_tombstones d WHERE d.tenant_id=i.tenant_id AND (
 (d.owner_kind='tenant' AND d.owner_id=i.tenant_id::text) OR (d.owner_kind='app' AND d.owner_id=i.app_id::text)
 OR (d.owner_kind='workflow_run' AND d.owner_id=i.workflow_run_id::text) OR (d.owner_kind='invocation' AND d.owner_id=i.id::text)
 OR (d.owner_kind='context_slot' AND d.owner_id=i.context_slot_key) OR (d.owner_kind='conversation' AND EXISTS (
 SELECT FROM external_agent_context_slots s WHERE s.tenant_id=i.tenant_id AND s.key=i.context_slot_key AND s.conversation_id::text=d.owner_id))))`

// A nested call belongs to production only when its root can be matched to
// a published workflow or a real app message under the original principal.
const productionExternal = ` (i.origin='production' OR i.origin='agent_call' AND EXISTS(
 SELECT FROM agent_calls c JOIN agent_call_parent_runs p ON p.tenant_id=c.tenant_id AND p.id=c.parent_run_id AND p.root_run_id=c.root_run_id
 JOIN agent_call_parent_runs r ON r.tenant_id=p.tenant_id AND r.root_run_id=p.root_run_id AND r.parent_call_id IS NULL
 AND r.principal_kind=p.principal_kind AND r.principal_id=p.principal_id
 WHERE c.id=i.id AND c.tenant_id=i.tenant_id AND c.target_kind='external' AND c.target_id=i.agent_id
 AND p.app_id=i.app_id AND p.principal_id=i.initiator_id AND c.context_id::text=i.binding_epoch AND i.connection_revision_id::text=c.snapshot_id
 AND (r.surface='agent_app' AND r.id=r.root_run_id AND EXISTS(
 SELECT FROM messages m WHERE m.id=r.source_message_id AND m.app_id=r.app_id AND m.conversation_id=r.conversation_id
 AND m.invoke_from IN ('web-app','service-api','openapi','explore','trigger'))
 OR r.surface='workflow' AND r.workflow_run_id=r.root_run_id AND EXISTS(
 SELECT FROM workflow_runs w WHERE w.id=r.workflow_run_id AND w.tenant_id=r.tenant_id AND w.app_id=r.app_id
 AND w.version<>'draft' AND w.triggered_from IN ('app-run','webhook','schedule','plugin')))))`

func (s *Store) ExternalMonitoringApps(ctx context.Context, sc domain.Scope) ([]domain.View, error) {
	var apps []domain.View
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(jsonb_agg(jsonb_build_object('id',a.id,'name',a.name,'type',a.mode) ORDER BY a.name,a.id),'[]')
 FROM apps a WHERE a.tenant_id=$1 AND a.id IN (SELECT i.app_id FROM external_agent_invocations i WHERE i.tenant_id=$1 AND i.agent_id=$2 AND i.deleted_at IS NULL
 UNION SELECT app_id FROM workflow_agent_node_bindings WHERE tenant_id=$1 AND agent_id=$2)`, sc.Tenant, sc.Agent).Scan(&apps)
	return apps, err
}

func (s *Store) ExternalMetrics(ctx context.Context, sc domain.Scope, w domain.ExternalWindow) (domain.View, error) {
	var result domain.View
	// Aggregating both levels from the same facts avoids averaging daily means
	// or substituting zero tokens for a peer that never reported usage.
	err := s.Pool.QueryRow(ctx, `WITH facts AS (
 SELECT timezone($3,timezone('UTC',i.dispatched_at))::date AS day,
 CASE WHEN i.ended_at>=i.started_at THEN extract(epoch FROM i.ended_at-i.started_at) END AS elapsed,u.total_tokens AS tokens
 FROM external_agent_invocations i LEFT JOIN external_agent_trace_usage_summaries u ON u.tenant_id=i.tenant_id AND u.invocation_id=i.id
 WHERE i.tenant_id=$1 AND i.agent_id=$2 AND i.dispatched_at>=$4 AND i.dispatched_at<$5 AND ($6 OR i.app_id=ANY($7::uuid[]))
 AND (i.retention_expires_at IS NULL OR i.retention_expires_at>now()) AND `+liveExternalInvocation+` AND `+productionExternal+`
 ), buckets AS (
 SELECT day,jsonb_build_object('calls',count(*),'average_call_duration',avg(elapsed),'reported_tokens',sum(tokens),
 'token_reporting_numerator',count(tokens),'token_reporting_denominator',count(*),
 'token_reporting_coverage',count(tokens)::float8/nullif(count(*),0)) AS metrics FROM facts GROUP BY GROUPING SETS ((day),())
 ), calendar AS (SELECT generate_series(timezone($3,timezone('UTC',$4::timestamp))::date::timestamp,
 timezone($3,timezone('UTC',$5::timestamp-interval '1 microsecond'))::date::timestamp,interval '1 day') AS day)
 SELECT jsonb_build_object('summary',(SELECT metrics FROM buckets WHERE day IS NULL),
 'days',jsonb_agg(jsonb_build_object('date',c.day::date,'metrics',coalesce(b.metrics,
 '{"calls":0,"average_call_duration":null,"reported_tokens":null,"token_reporting_numerator":0,"token_reporting_denominator":0,"token_reporting_coverage":null}'::jsonb))
 ORDER BY c.day)) FROM calendar c LEFT JOIN buckets b ON b.day=c.day`, sc.Tenant, sc.Agent, w.Zone, w.Start, w.End, w.AllApps, w.Apps).Scan(&result)
	return result, err
}
