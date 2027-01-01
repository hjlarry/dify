package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// External Agent invocations retain their original owner across a workspace
// switch. Celery only claims ready/leased commands. The Go worker claims
// go_ready/go_leased commands, including after its process restarts.
func insertExternalRun(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun, due time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO external_agent_invocations
 (id,tenant_id,agent_id,request_key,execution_key,origin,initiator_id,app_id,workflow_run_id,node_execution_id,node_id,
 frame_id,binding_epoch,connection_revision_id,sequence,retry_of,message_id,submission_state,local_state,remote_state,cancel_state,
 version,test_generation,tracing_enabled,request_payload,runtime_snapshot,job_config,asset_snapshot,
 logical_deadline,background_queries,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,nullif($9,'')::uuid,nullif($10,'')::uuid,$11,$12,$13,$14,$15,
 nullif($16,'')::uuid,$17,$18,$19,$20,$21,$22,$23,$24,'{}',$25,$26,$27,$28,0,now(),now())`,
		v.ID, v.Owner.Tenant, v.Agent, v.Key(), v.ExecutionKey(), v.Owner.Origin, v.Owner.Actor, v.Owner.App, v.Identity.WorkflowRun,
		v.Caller, v.Identity.Node, v.Identity.Frame, v.Identity.Epoch, v.Revision, v.Sequence, v.RetryOf, v.Message, v.Submission, v.State,
		v.Remote, v.Cancel, v.Version, v.Generation, v.Tracing, v, v.Job, v.Asset, v.Logical)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO external_agent_commands
 (id,tenant_id,invocation_id,command_key,kind,next_run_at,state,fence,attempts,background,payload,created_at)
 VALUES(public.uuidv7(),$1,$2,$3,'dispatch',$4,'go_ready',0,0,false,'{}',now())`, v.Owner.Tenant, v.ID, v.ID+":go", due)
	return err
}

func saveExternalRun(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) error {
	v.Version++
	tag, err := tx.Exec(ctx, `UPDATE external_agent_invocations SET version=$3,runtime_snapshot=$4,job_config=$5,
 submission_state=$6,local_state=$7,remote_state=$8,cancel_state=$9,
 remote_task_id=nullif($10,''),remote_context_id=nullif($11,''),outputs=$12,error_code=nullif($13,''),error_message=nullif($14,''),
 dispatched_at=$15,started_at=CASE WHEN $15::timestamp IS NULL THEN NULL ELSE $16::timestamp END,
 ended_at=$17,local_wait_ended_at=$18,wait_deadline=$19,tracking_deadline=$20,cancellation_deadline=$21,
 test_expires_at=CASE WHEN origin='overview_test' THEN coalesce(test_expires_at,$18::timestamp+interval '24 hours') END,
 background_queries=$22,updated_at=now(),
 response_payload=CASE WHEN origin='agent_call' THEN $24::jsonb ELSE response_payload END WHERE tenant_id=$1 AND id=$2 AND version=$23 AND deleted_at IS NULL`,
		v.Owner.Tenant, v.ID, v.Version, v, v.Job, v.Submission, v.State, v.Remote, v.Cancel, v.Task, v.Context, v.Outputs, v.Error, v.Description,
		v.Dispatched, v.Started, v.Ended, v.WaitEnded, v.Wait, v.Track, v.CancelUntil, v.Queries, v.Version-1, v.CallObservation())
	if err == nil && tag.RowsAffected() != 1 {
		return domain.ErrExternalConflict
	}
	return err
}

func externalRuntimeOwner(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) error {
	sc := v.Scope()
	if sc.App == "" {
		if v.Owner.Origin != "overview_test" || v.Owner.Role != "account" {
			return domain.ErrForbidden
		}
		return externalWriter(ctx, tx, sc, true)
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM apps a JOIN tenants t ON t.id=a.tenant_id AND t.status='normal'
 WHERE a.tenant_id=$1 AND a.id=$2 AND a.status='normal' AND NOT EXISTS (
 SELECT 1 FROM external_agent_data_tombstones d WHERE d.tenant_id=a.tenant_id AND
 ((d.owner_kind='tenant' AND d.owner_id=t.id::text) OR (d.owner_kind='app' AND d.owner_id=a.id::text)))
 AND (($4='account' AND EXISTS(SELECT FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$3 AND role IN ('owner','admin','editor')))
 OR ($4='end_user' AND EXISTS(SELECT FROM end_users WHERE tenant_id=$1 AND app_id=$2 AND id=$3))))`,
		sc.Tenant, sc.App, sc.Account, v.Owner.Role).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return domain.ErrForbidden
	}
	return nil
}

func externalPageActive(ctx context.Context, tx pgx.Tx, sc domain.Scope, page string) error {
	var left bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM external_agent_data_tombstones
 WHERE tenant_id=$1 AND owner_kind='test_page' AND owner_id=$2)`, sc.Tenant, domain.ExternalDigest(sc.Account+":"+page)).Scan(&left)
	if err != nil {
		return err
	}
	if left {
		return domain.ErrExternalPageClosed
	}
	return nil
}

func pinExternalAsset(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) error {
	var enabled, tracing bool
	var generation int
	var revision string
	err := tx.QueryRow(ctx, `SELECT h.enabled,h.tracing_enabled,h.test_display_generation,h.active_connection_revision_id::text,
 jsonb_build_object('id',g.id,'name',g.name,'description',g.description,'role',g.role,'icon',g.icon,'icon_type',g.icon_type,
 'icon_background',g.icon_background,'metadata_revision',h.metadata_revision)`+externalJoin+`
 WHERE `+activeExternal+` AND g.id=$2 FOR SHARE OF g,h`, v.Owner.Tenant, v.Agent).Scan(&enabled, &tracing, &generation, &revision, &v.Asset)
	if err != nil {
		return externalNotFound(err)
	}
	if v.Owner.Origin == "overview_test" {
		if v.Generation == nil || generation != *v.Generation {
			return domain.ErrExternalConflict
		}
		page, _ := v.Job["page_session_id"].(string)
		if err = externalPageActive(ctx, tx, v.Scope(), page); err != nil {
			return err
		}
	} else if !enabled {
		return domain.ErrExternalTest
	}
	if v.Revision != "" && v.Revision != revision {
		return domain.ErrExternalConflict
	}
	v.Revision = revision
	if v.Owner.Origin != "agent_call" {
		v.Tracing = tracing
	}
	return nil
}

func (s *Store) StartExternal(ctx context.Context, v *domain.ExternalRun) (*domain.ExternalRun, error) {
	saved := v
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := externalRuntimeOwner(ctx, tx, v); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", v.Owner.Tenant+v.Key()); err != nil {
			return err
		}
		if err := pinExternalAsset(ctx, tx, v); err != nil {
			return err
		}
		if v.Owner.Origin == "overview_test" {
			if err := bindTestInputs(ctx, tx, v); err != nil {
				return err
			}
		}
		var existing domain.ExternalRun
		var expired bool
		err := tx.QueryRow(ctx, `SELECT runtime_snapshot,deleted_at IS NOT NULL OR coalesce(test_expires_at<=now(),false)
  FROM external_agent_invocations WHERE tenant_id=$1 AND request_key=$2 FOR SHARE`, v.Owner.Tenant, v.Key()).Scan(&existing, &expired)
		if err == nil {
			if expired {
				return domain.ErrExternalGone
			}
			if !existing.SameRequest(v) {
				return domain.ErrExternalConflict
			}
			saved = &existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return insertExternalRun(ctx, tx, v, v.Started)
	})
	return saved, externalWriteError(err)
}

const externalOwned = ` i.tenant_id=$1 AND i.agent_id=$2 AND i.initiator_id=$3 AND i.id=$4 AND i.origin=$5
 AND i.app_id IS NOT DISTINCT FROM nullif($6,'')::uuid `

func (s *Store) ReadExternal(ctx context.Context, sc domain.Scope, id, origin string) (*domain.ExternalRun, domain.View, error) {
	if uuid.Validate(id) != nil {
		return nil, nil, domain.ErrAgentMissing
	}
	var v domain.ExternalRun
	var expired bool
	var stats domain.View
	err := s.Pool.QueryRow(ctx, `WITH anchor AS (SELECT i.* FROM external_agent_invocations i WHERE `+externalOwned+`),
 attempts AS (SELECT i.* FROM external_agent_invocations i JOIN anchor a ON i.tenant_id=a.tenant_id AND i.agent_id=a.agent_id
 AND i.initiator_id=a.initiator_id AND i.origin=a.origin AND i.app_id IS NOT DISTINCT FROM a.app_id
 AND (a.origin<>'agent_call' OR i.id=a.id) AND i.execution_key=a.execution_key AND i.test_generation IS NOT DISTINCT FROM a.test_generation
 AND i.workflow_run_id IS NOT DISTINCT FROM a.workflow_run_id AND i.node_id=a.node_id),
 latest AS (SELECT * FROM attempts ORDER BY sequence DESC LIMIT 1)
 SELECT l.runtime_snapshot,l.deleted_at IS NOT NULL OR a.deleted_at IS NOT NULL OR coalesce(least(l.test_expires_at,a.test_expires_at)<=now(),false),
 (SELECT jsonb_build_object('elapsed_time',greatest(0,extract(epoch from (coalesce(l.local_wait_ended_at,now()) - min(i.dispatched_at))))
  *CASE WHEN count(i.dispatched_at)>0 THEN 1 ELSE NULL END,
 'total_tokens',CASE WHEN count(i.dispatched_at)>0 AND count(i.dispatched_at)=count(u.total_tokens) THEN sum(u.total_tokens) END,
 'attempt_count',count(i.dispatched_at),'token_reporting_numerator',count(u.total_tokens),'token_reporting_denominator',count(i.dispatched_at))
 FROM attempts i LEFT JOIN external_agent_trace_usage_summaries u ON u.tenant_id=i.tenant_id AND u.invocation_id=i.id
 WHERE i.sequence<=l.sequence) FROM latest l CROSS JOIN anchor a`,
		sc.Tenant, sc.Agent, sc.Account, id, origin, sc.App).Scan(&v, &expired, &stats)
	if err != nil {
		return nil, nil, externalNotFound(err)
	}
	if expired {
		return nil, nil, domain.ErrExternalGone
	}
	return &v, stats, nil
}

func (s *Store) RuntimeConnection(ctx context.Context, sc domain.Scope, revision string) (domain.Connection, error) {
	var c domain.Connection
	err := s.Pool.QueryRow(ctx, `SELECT id::text,endpoint,interface_url,auth_type,agent_card,capabilities,profile
 FROM external_agent_connection_revisions WHERE tenant_id=$1 AND agent_id=$2 AND id=$3 AND secret_cleared_at IS NULL`,
		sc.Tenant, sc.Agent, revision).Scan(&c.ID, &c.Endpoint, &c.Interface, &c.AuthType, &c.Card, &c.Capabilities, &c.Profile)
	return c, externalNotFound(err)
}
