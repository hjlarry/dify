package repo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// This runs in the transaction which commits send_started. Re-reading the
// current switch after a network request could broaden content permission.
func freezeExternalTargets(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun) error {
	var frozen bool
	err := tx.QueryRow(ctx, `INSERT INTO external_agent_trace_records(invocation_id,tenant_id,agent_id,state,revision,targets_frozen,payload_bytes,diagnostics,created_at,updated_at)
 VALUES($1,$2,$3,CASE WHEN $4 THEN 'collecting' ELSE 'not_requested' END,0,true,0,'[]',now(),now())
 ON CONFLICT(invocation_id) DO UPDATE SET targets_frozen=true WHERE NOT external_agent_trace_records.targets_frozen AND external_agent_trace_records.tenant_id=$2
 RETURNING targets_frozen`, v.ID, v.Owner.Tenant, v.Agent, v.Tracing).Scan(&frozen)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Call capture was frozen by the root. Never inherit asset destinations
	// or upgrade the root's consent after dispatch.
	if v.Owner.Origin == "agent_call" {
		return nil
	}
	var source *bool
	var policy domain.TracePolicy
	q := sqlc.New(tx)
	sc := v.Scope()
	if v.Owner.App != nil {
		policy, err = tracePolicy(ctx, q, sc)
		if err != nil {
			return err
		}
		source = &policy.CaptureContent
	}
	_, err = tx.Exec(ctx, `INSERT INTO external_agent_trace_targets(id,tenant_id,invocation_id,target_kind,target_id,provider,config_revision,encrypted_config,capture_content,capture_policy)
 SELECT public.uuidv7(),tenant_id,$1,'asset',agent_id,provider,revision::text,encrypted_config,
 capture_content AND coalesce($4::boolean,true),jsonb_build_object('version',1,'source_app_capture_content',$4::boolean,'target_capture_content',capture_content)
 FROM external_agent_tracing_configs WHERE tenant_id=$2 AND agent_id=$3 AND enabled`, v.ID, v.Owner.Tenant, v.Agent, source)
	if err != nil || !policy.Enabled || !policy.CaptureAgent || policy.Provider == nil {
		return err
	}
	cfg, err := q.ConsoleTraceConfig(ctx, sqlc.ConsoleTraceConfigParams{Tenant: sc.Tenant, App: sc.App, Provider: *policy.Provider})
	if err != nil || !cfg.Active || cfg.ID == "" || cfg.Config == "" {
		return err
	}
	updated := cfg.UpdatedAt.Time.Format(time.DateTime)
	if cfg.UpdatedAt.Time.Nanosecond() != 0 {
		updated = cfg.UpdatedAt.Time.Format("2006-01-02 15:04:05.000000")
	}
	revision := domain.ExternalDigest(cfg.ID + ":" + updated)
	_, err = tx.Exec(ctx, `INSERT INTO external_agent_trace_targets(id,tenant_id,invocation_id,target_kind,target_id,provider,config_revision,encrypted_config,capture_content,capture_policy)
 VALUES(public.uuidv7(),$1,$2,'app',$3,$4,$5,$6::jsonb,$7,jsonb_build_object('version',1,'source_app_capture_content',$7::boolean,'target_capture_content',true))`, sc.Tenant, v.ID, sc.App, *policy.Provider, revision, cfg.Config, policy.CaptureContent)
	return err
}

func recordExternalTrace(ctx context.Context, tx pgx.Tx, v *domain.ExternalRun, items []domain.ExternalObservation) error {
	if len(items) == 0 || !v.Tracing || v.Dispatched == nil {
		return nil
	}
	snap, err := externalTraceRecord(ctx, tx, v.Owner.Tenant, v.ID, true)
	if err != nil {
		return err
	}
	rows := make(map[string]domain.ExternalTraceRow, len(snap.Rows))
	for _, step := range snap.Rows {
		rows[step.Key] = step
	}
	changed := map[string]domain.ExternalTraceRow{}
	var count int
	err = tx.QueryRow(ctx, "SELECT count(*) FROM external_agent_trace_receipts WHERE tenant_id=$1 AND invocation_id=$2", v.Owner.Tenant, v.ID).Scan(&count)
	if err != nil {
		return err
	}
	issue := func(s string) {
		if !slices.Contains(snap.Diagnostics, s) && len(snap.Diagnostics) < 128 {
			snap.Diagnostics = append(snap.Diagnostics, s)
		}
	}
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.Hash] {
			continue
		}
		seen[item.Hash] = true
		if count >= domain.ExternalTraceMaxSteps {
			issue("trace_receipt_limit")
			break
		}
		tag, err := tx.Exec(ctx, `INSERT INTO external_agent_trace_receipts(id,tenant_id,invocation_id,receipt_key,payload_hash,source_id,dialect,received_at)
   SELECT public.uuidv7(),$1,$2,$3,$4,$5,$6,now() WHERE NOT EXISTS(SELECT FROM external_agent_trace_receipts WHERE tenant_id=$1 AND invocation_id=$2 AND payload_hash=$4::varchar)
   ON CONFLICT DO NOTHING`, v.Owner.Tenant, v.ID, domain.ExternalDigest(item.Source+":"+item.Hash), item.Hash, item.Source, item.Dialect)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		count++
		issues := len(snap.Diagnostics)
		modified := false
		for _, d := range item.Issues {
			issue(d)
		}
		for _, r := range item.Steps {
			if v.Owner.Origin == "agent_call" && v.Job["agent_call_trace_capture_content"] != true {
				r.Raw = map[string]any{}
				r.Error = nil
			}
			size := 0
			if old, exists := rows[r.Key]; exists {
				if old.Hash == r.Hash {
					continue
				}
				merged, ok := old.Enrich(r)
				if !ok {
					issue("step_identity_conflict")
					continue
				}
				if old.Hash == merged.Hash {
					continue
				}
				r = merged
				size -= old.Size()
			} else if len(rows) >= domain.ExternalTraceMaxSteps {
				issue("trace_step_limit")
				continue
			}
			size += r.Size()
			if snap.Bytes+size > domain.ExternalTraceMaxBytes {
				issue("trace_payload_limit")
				continue
			}
			snap.Bytes += size
			rows[r.Key], changed[r.Key] = r, r
			modified = true
		}
		state := "empty"
		if len(rows) > 0 {
			state = "received"
		} else if len(item.Issues) > 0 {
			state = "unavailable"
		}
		if modified || state != snap.State || len(snap.Diagnostics) > issues {
			snap.Revision++
		}
		snap.State = state
	}
	if len(changed) > 0 {
		batch := make([]domain.ExternalTraceRow, 0, len(changed))
		for _, item := range items {
			for _, r := range item.Steps {
				if cur, ok := changed[r.Key]; ok {
					batch = append(batch, cur)
					delete(changed, r.Key)
				}
			}
		}
		data, e := json.Marshal(batch)
		if e != nil {
			return e
		}
		_, err = tx.Exec(ctx, `INSERT INTO external_agent_trace_steps(id,tenant_id,invocation_id,step_key,payload_hash,trace_path,remote_trace_id,remote_step_id,parent_step_id,kind,name,started_at,ended_at,status,error,total_tokens,raw_data)
   SELECT public.uuidv7(),$1,$2,x.key,x.payload_hash,x.trace_path,x.trace_id,x.step_id,x.parent_step_id,x.kind,x.name,x.started_at,x.ended_at,x.status,x.error,x.total_tokens,x.raw_data
   FROM jsonb_to_recordset($3::jsonb) x(key text,payload_hash text,trace_path jsonb,trace_id text,step_id text,parent_step_id text,kind text,name text,started_at timestamp,ended_at timestamp,status text,error text,total_tokens bigint,raw_data jsonb)
   ON CONFLICT(tenant_id,invocation_id,step_key) DO UPDATE SET payload_hash=excluded.payload_hash,parent_step_id=excluded.parent_step_id,
   kind=excluded.kind,name=excluded.name,started_at=excluded.started_at,ended_at=excluded.ended_at,status=excluded.status,error=excluded.error,
   total_tokens=excluded.total_tokens,raw_data=excluded.raw_data`, v.Owner.Tenant, v.ID, data)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO external_agent_trace_records(invocation_id,tenant_id,agent_id,state,revision,targets_frozen,payload_bytes,diagnostics,created_at,updated_at)
 VALUES($1,$2,$3,$4,$5,false,$6,$7,now(),now()) ON CONFLICT(invocation_id) DO UPDATE SET state=excluded.state,revision=excluded.revision,
 payload_bytes=excluded.payload_bytes,diagnostics=excluded.diagnostics,updated_at=now() WHERE external_agent_trace_records.tenant_id=$2`, v.ID, v.Owner.Tenant, v.Agent, snap.State, snap.Revision, snap.Bytes, snap.Diagnostics)
	return err
}
