package repo_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

func TestTraceTerminalCAS(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	id := uuid.NewString
	app, err := s.Create(ctx, sc, domain.Metadata{Name: "Recovery", Mode: "chat"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc.App = app
	if err = s.SaveTraceConfig(ctx, sc, "langsmith", `{"api_key":"sealed"}`, nil, true); err != nil {
		t.Fatal(err)
	}
	user, conv, msg := id(), id(), id()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','public-user')`, user, sc.Tenant, app)
	exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'chat','C','{}','normal','api')`, conv, app)
	exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,from_end_user_id,status,created_at,updated_at,message_metadata)
 VALUES($1,$2,$3,'{}','prompt','[]',0,'reply',0,'USD','api',$4,'normal',now()-interval '2 min',now()-interval '1 min',
 '{"annotation_reply":null,"retriever_resources":[],"reasoning":null,"usage":{"prompt_tokens":1,"completion_tokens":2}}')`, msg, app, conv, user)
	origin := domain.TraceOrigin{Tenant: sc.Tenant, App: app, Kind: "message", Source: msg, Session: conv}
	snap, err := s.FreezeTrace(ctx, origin)
	if err != nil {
		t.Fatal(err)
	}
	_, inv, err := s.OpenTraceInvocation(ctx, sc.Tenant, snap.Ref.ID, domain.TraceAttempt{Agent: id()})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := s.PendingTraceTerminals(ctx)
	if err != nil || len(pending) != 1 || pending[0].Ref != snap.Ref {
		t.Fatal(len(pending), err)
	}
	before := pending[0]
	record, err := s.TraceMessageRecord(ctx, before)
	if err != nil || !record.Progress.Pending || record.Message.User != "public-user" || record.Message.Outputs != "reply" {
		t.Fatal(err, record)
	}
	b, err := domain.ParseTraceBatch(map[string]any{"run_id": snap.Ref.ID, "invocation_id": inv.ID, "batch_id": id(), "spans": []any{}, "final": true})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.IngestTrace(ctx, b, 10, 4096); err != nil {
		t.Fatal(err)
	}
	if err = s.StoreTraceTerminal(ctx, before, domain.TraceTree{}, "agent_trace_collection_incomplete"); err != nil {
		t.Fatal(err)
	}
	current, err := s.FrozenTrace(ctx, origin)
	if err != nil || current.State != "collecting" || current.Observed.Equal(before.Observed) {
		t.Fatal("stale failure", err)
	}
	record, err = s.TraceMessageRecord(ctx, current)
	if err != nil || record.Progress.Pending {
		t.Fatal(err)
	}
	if ok, reason := record.Progress.Due(time.Now().Add(time.Minute), 3*time.Minute); !ok || reason != "" {
		t.Fatal(reason)
	}
	tree, err := current.MessageTree(record.Message)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.StoreTraceTerminal(ctx, current, tree, ""); err != nil {
		t.Fatal(err)
	}
	if err = s.StoreTraceTerminal(ctx, current, domain.TraceTree{}, "late_failure"); err != nil {
		t.Fatal(err)
	}
	pending, err = s.PendingTraceTerminals(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatal(len(pending), err)
	}
	refs, err := s.PendingTraces(ctx, time.Hour, time.Hour, false)
	if err != nil || len(refs) != 1 || refs[0] != snap.Ref {
		t.Fatal(refs, err)
	}
}

func TestEnterpriseMessageSource(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	app, err := s.Create(ctx, sc, domain.Metadata{Name: "Messages", Mode: "chat"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString
	user, conv, msg := id(), id(), id()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','public-user')`, user, sc.Tenant, app)
	exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'chat','C','{}','normal','api')`, conv, app)
	exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,from_end_user_id,status,created_at,updated_at,message_metadata)
 VALUES($1,$2,$3,'{}','prompt','[]',0,'reply',0,'USD','api',$4,'normal',now()-interval '2 min',now()-interval '1 min',
 '{"annotation_reply":null,"retriever_resources":[],"reasoning":null,"usage":{"prompt_tokens":1,"completion_tokens":2}}')`, msg, app, conv, user)
	scope := telemetry.Scope{Tenant: sc.Tenant, App: app}
	if name, workspace, err := s.EnterpriseNames(ctx, scope); err != nil || name != "Messages" || workspace == "" {
		t.Fatal(name, workspace, err)
	}
	if name, workspace, err := s.EnterpriseNames(ctx, telemetry.Scope{Tenant: sc.Tenant}); err != nil || name != "" || workspace == "" {
		t.Fatal(name, workspace, err)
	}
	if _, _, err := s.EnterpriseNames(ctx, telemetry.Scope{Tenant: id(), App: app}); !errors.Is(err, telemetry.ErrSourceMissing) {
		t.Fatal("foreign app accepted", err)
	}
	if _, err = s.EnterpriseMessage(ctx, telemetry.Scope{Tenant: id(), App: app}, msg); !errors.Is(err, telemetry.ErrSourceMissing) {
		t.Fatal("foreign message accepted", err)
	}
	first, err := s.EnterpriseMessage(ctx, scope, msg)
	if err != nil || first.Account != "" || first.EndUser != user || first.FirstToken != nil || first.Generate != nil || first.Mode != "chat" || first.Source != "api" || first.Run != "" {
		t.Fatal(first, err)
	}
	exec(`UPDATE messages SET message_tokens=9,answer_tokens=3,message_metadata='{"usage":{"time_to_first_token":0,"time_to_generate":1.25}}',model_id='sample',model_provider='demo' WHERE id=$1`, msg)
	second, err := s.EnterpriseMessage(ctx, scope, msg)
	if err != nil || second.Usage.Total != 12 || second.FirstToken == nil || *second.FirstToken != 0 || second.Generate == nil || *second.Generate != 1.25 || second.Usage.Model != "sample" || second.Usage.Provider != "demo" || second.Answer != "reply" || second.Conversation != conv {
		t.Fatal(second, err)
	}
	run, log, dataset, other := id(), id(), id(), id()
	exec("UPDATE messages SET workflow_run_id=$2 WHERE id=$1", msg, run)
	exec(`INSERT INTO workflow_app_logs(id,tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
    VALUES ($1,$2,$3,gen_random_uuid(),$4,'service-api','end-user',$5),(gen_random_uuid(),gen_random_uuid(),$3,gen_random_uuid(),$4,'service-api','end-user',$5)`, log, sc.Tenant, app, run, user)
	linked, err := s.EnterpriseMessage(ctx, scope, msg)
	if err != nil || linked.AppLog != log || linked.Run != run {
		t.Fatal(linked.AppLog, err)
	}
	exec(`INSERT INTO datasets(id,tenant_id,name,created_by,embedding_model,embedding_model_provider) VALUES
       ($1,$3,'Scope',$4,'embed','demo'),($2,gen_random_uuid(),'Foreign',$4,'secret','other')`, dataset, other, sc.Tenant, sc.Account)
	models, err := s.EnterpriseEmbeddings(ctx, sc.Tenant, []string{dataset, dataset, other})
	if err != nil || len(models) != 1 || models[dataset].Provider != "demo" || models[dataset].Model != "embed" {
		t.Fatal("incorrect retrieval scope", err)
	}
}
