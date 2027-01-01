package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Insert the immutable delivery with the terminal invocation. The classic
// reconciler uses this same identity when checking for missing deliveries.
func enqueueExternalTrace(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun, inputs map[string]any) error {
	if v.Dispatched == nil || v.Ended == nil || v.Ended.Before(v.Started) || v.State == "retry_pending" || v.Owner.Origin == "agent_call" {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT t.target_kind,t.target_id::text,t.provider,t.config_revision,t.capture_content,
 (t.capture_policy->>'source_app_capture_content')::boolean,coalesce((t.capture_policy->>'target_capture_content')::boolean,false),u.total_tokens
 FROM external_agent_trace_targets t LEFT JOIN external_agent_trace_usage_summaries u ON u.tenant_id=t.tenant_id AND u.invocation_id=t.invocation_id
 WHERE t.tenant_id=$1 AND t.invocation_id=$2`, v.Owner.Tenant, v.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var targets []domain.ExternalTraceTarget
	var total *int64
	for rows.Next() {
		var t domain.ExternalTraceTarget
		if err = rows.Scan(&t.Kind, &t.ID, &t.Provider, &t.Revision, &t.Capture, &t.SourceAllowed, &t.TargetAllowed, &total); err != nil {
			return err
		}
		targets = append(targets, t)
	}
	if err = rows.Err(); err != nil || len(targets) == 0 {
		return err
	}
	record, err := externalTraceRecord(ctx, tx, v.Owner.Tenant, v.ID, true)
	if errors.Is(err, domain.ErrAgentMissing) {
		return nil
	}
	if err != nil || !record.Frozen {
		return err
	}
	for _, t := range targets {
		tree := v.TraceTree(t, record, inputs, total)
		key, _ := json.Marshal([]any{v.ID, t.Kind, t.ID, t.Revision, record.Revision})
		_, err = tx.Exec(ctx, `INSERT INTO external_agent_trace_deliveries(id,tenant_id,invocation_id,delivery_key,target_kind,target_id,provider,config_revision,payload_revision,
  encrypted_config,trace_payload,capture_content,state,attempts,next_attempt_at,created_at,updated_at)
  SELECT public.uuidv7(),tenant_id,invocation_id,$3,target_kind,target_id,provider,config_revision,$4,encrypted_config,$5,capture_content,'go_pending',0,now(),now(),now()
  FROM external_agent_trace_targets WHERE tenant_id=$1 AND invocation_id=$2 AND target_kind=$6 AND target_id=$7 AND provider=$8 AND config_revision=$9
  ON CONFLICT(tenant_id,delivery_key) DO NOTHING`, v.Owner.Tenant, v.ID, domain.ExternalDigest(pyjson.Format(key, true)), record.Revision, tree, t.Kind, t.ID, t.Provider, t.Revision)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ClaimExternalTrace(ctx context.Context, standalone bool) (*domain.ExternalTraceDelivery, error) {
	var d domain.ExternalTraceDelivery
	d.Lease = uuid.NewString()
	var state string
	err := s.Pool.QueryRow(ctx, `WITH due AS (
 SELECT d.id,d.tenant_id,d.state IN ('exporting','go_exporting') AS expired FROM external_agent_trace_deliveries d
 JOIN external_agent_invocations i ON i.tenant_id=d.tenant_id AND i.id=d.invocation_id
 WHERE ((d.state IN ('go_pending','go_retrying') OR $1 AND d.state IN ('pending','retrying')) AND coalesce(d.next_attempt_at<=now(),true)
 OR (d.state='go_exporting' OR $1 AND d.state='exporting') AND d.lease_until<=now()) AND `+retainedExternal+`
 ORDER BY d.next_attempt_at,d.created_at LIMIT 1 FOR UPDATE OF d SKIP LOCKED)
 UPDATE external_agent_trace_deliveries d SET state=CASE WHEN due.expired THEN 'uncertain' ELSE 'go_exporting' END,
 lease_token=CASE WHEN due.expired THEN d.lease_token ELSE $2 END,lease_until=now()+interval '120 seconds',
 attempts=d.attempts+CASE WHEN due.expired THEN 0 ELSE 1 END,updated_at=now(),error_code=CASE WHEN due.expired THEN 'export_lease_expired' END
 FROM due WHERE d.id=due.id AND d.tenant_id=due.tenant_id
 RETURNING d.id::text,d.tenant_id::text,d.invocation_id::text,d.state,d.provider,d.encrypted_config::text,d.trace_payload,d.lease_until`,
		standalone, d.Lease).Scan(&d.ID, &d.Tenant, &d.Invocation, &state, &d.Provider, &d.Encrypted, &d.Tree, &d.Until)
	if errors.Is(err, pgx.ErrNoRows) || state == "uncertain" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Store) ExternalTraceLive(ctx context.Context, d *domain.ExternalTraceDelivery) bool {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM external_agent_trace_deliveries d
 JOIN external_agent_invocations i ON i.tenant_id=d.tenant_id AND i.id=d.invocation_id
 WHERE d.tenant_id=$1 AND d.id=$2 AND d.lease_token=$3 AND d.state='go_exporting' AND d.lease_until>now() AND `+retainedExternal+`)`, d.Tenant, d.ID, d.Lease).Scan(&ok)
	return err == nil && ok
}

func (s *Store) FinishExternalTrace(ctx context.Context, d *domain.ExternalTraceDelivery, result domain.TraceExportResult) error {
	state, code := "failed", result.Code
	switch result.Outcome {
	case domain.TraceAcknowledged:
		state, code = "accepted", ""
	case domain.TraceRetryable:
		state, code = "go_retrying", "provider_retryable"
	case domain.TraceUncertain:
		state, code = "uncertain", "delivery_uncertain"
	default:
		if code == "" {
			code = "provider_rejected"
		}
	}
	_, err := s.Pool.Exec(ctx, `UPDATE external_agent_trace_deliveries SET state=CASE WHEN $4::varchar='go_retrying' AND attempts>=8 THEN 'failed' ELSE $4 END,
 error_code=nullif($5,''),trace_url=nullif($6,''),next_attempt_at=CASE WHEN $4='go_retrying' AND attempts<8 THEN now()+interval '1 second'*least(300,1<<attempts) END,
 lease_token=NULL,lease_until=NULL,updated_at=now() WHERE tenant_id=$1 AND id=$2 AND lease_token=$3 AND state IN ('go_exporting','uncertain')`,
		d.Tenant, d.ID, d.Lease, state, code, result.TraceURL)
	return err
}
