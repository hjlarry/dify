package knowledge_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *fixture) caller() domain.Caller {
	c.T.Helper()
	caller := domain.Caller{Tenant: c.Tenant, App: uuid.NewString(), Role: "account", User: c.Account}
	pgtest.Exec(c.T, c.Storage.PG, "INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Workflow','workflow',true,true)", caller.App, c.Tenant)
	return caller
}

type knowledgePlan struct{ commercial.CommunityPorts }

func (knowledgePlan) KnowledgeRateLimit(context.Context, string) (int64, error) { return 3, nil }
func (knowledgePlan) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	return commercial.TenantEntitlements{Plan: "sandbox", BillingEnabled: true}, nil
}

func TestRetrievalAdmission(t *testing.T) {
	c := setup(t)
	ctx, key := t.Context(), c.key()
	a, b := c.economy(key, "A"), c.economy(key, "B")
	doc := c.createText(key, b, "doc", "body", object{"process_rule": customRule()})
	c.indexed(doc)
	s := c.svc
	caller := c.caller()
	role, err := s.Store.RetrievalRole(ctx, caller)
	if role != "owner" || err != nil {
		t.Fatal(role, err)
	}
	ids, err := s.Store.Available(ctx, c.Tenant, []string{a, b, uuid.NewString()})
	if err != nil || !slices.Equal(ids, []string{b}) {
		t.Fatal(ids, err)
	}
	caller.Role, caller.User = "end-user", uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','abc')", caller.User, c.Tenant, caller.App)
	if role, err = s.Store.RetrievalRole(ctx, caller); err != nil || role != "end-user" {
		t.Fatal(role, err)
	}
	other := caller
	other.App = c.caller().App
	if _, err = s.Store.RetrievalRole(ctx, other); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	if err = s.Store.RecordRetrieval(ctx, caller, []string{b, uuid.NewString()}, nil, "check"); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	var n int
	if err = c.Storage.PG.QueryRow(ctx, "SELECT count(*) FROM dataset_queries WHERE dataset_id=$1", b).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	s.Auth.SaaS = knowledgePlan{}
	s.Auth.Config.BillingEnabled = true
	c.call(key, "POST", "/"+b+"/documents/"+doc+"/segments", object{}, 403)
	out := make(chan error, 10)
	for range cap(out) {
		go func() { out <- s.CheckKnowledgeRate(ctx, c.Tenant) }()
	}
	for range cap(out) {
		err = <-out
		var why *identity.Rejection
		if err == nil {
			n++
		} else if !errors.As(err, &why) || why.Status != 403 {
			t.Fatal(err)
		}
	}
	if n != 3 {
		t.Fatalf("%d requests admitted", n)
	}
	if err = s.CheckKnowledgeRate(ctx, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	c.call(key, "GET", "/"+b, nil, 200)
	c.call(key, "POST", "/"+b+"/retrieve", object{"query": "body"}, 403)
}

func TestAppRetrievalAndCitations(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	db, ctx, key := c.Storage.PG, t.Context(), c.key()
	a, b := c.economy(key, "guide"), c.highQuality(key, "tour")
	c.vectors()
	doc := c.createText(key, a, "manual", "workflow", nil)
	c.ingest()
	c.refresh()
	seg := c.expectText(key, a, "workflow", "workflow")
	guide := c.createText(key, b, "model", "agent", nil)
	c.ingest()
	c.refresh()
	bound, other := upload(t, c, "manual.txt", "test"), upload(t, c, "private.txt", "other")
	pgtest.Exec(t, db, `INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id) VALUES(uuid_generate_v4(),$1,$2,$3,$4,$5)`, c.Tenant, a, doc, seg, bound)
	link := "/files/" + bound + "/file-preview"
	unbound := "/files/" + other + "/file-preview"
	body := "workflow " + link + "?sign=old " + unbound + "?sign=old"
	pgtest.Exec(t, db, "UPDATE document_segments SET content=$1,answer='instructions' WHERE id=$2", body, seg)
	pgtest.Exec(t, db, `UPDATE documents SET doc_metadata='{"version":2}' WHERE id=$1`, doc)
	req := domain.Search{Caller: c.caller(), Mode: "multiple", Query: "workflow", Datasets: []string{a, b, a, uuid.NewString()}, TopK: 1}
	if _, err := c.svc.Retrieve(ctx, req); err == nil {
		t.Fatal("mixed indexes need a reranker")
	}
	req.Rerank = true
	req.Reranker = &domain.Selection{Model: "score", Provider: "test"}
	calls := 0
	c.svc.Rank = func(ctx context.Context, q domain.RerankRequest) (domain.Ranking, error) {
		calls++
		if q.Caller != req.Caller || !slices.Equal(q.Documents, []string{body, "agent"}) || q.Query != "workflow" {
			t.Errorf("unexpected request %+v", q)
		}
		pgtest.Exec(t, db, "UPDATE documents SET enabled=false WHERE id=$1", guide)
		return domain.Ranking{Docs: []domain.Score{{Index: 1, Score: 1}, {Index: 0, Score: .8}}}, nil
	}
	out, err := c.svc.Retrieve(ctx, req)
	if err != nil || calls != 1 || len(out.Sources) != 1 {
		t.Fatal(out, err, calls)
	}
	s := out.Sources[0]
	meta, content := domain.Child(s["metadata"]), domain.Text(s["content"])
	if meta["_source"] != "knowledge" || meta["document_id"] != doc || meta["segment_id"] != seg || meta["score"] != .8 || meta["segment_hit_count"] != int32(0) || meta["position"] != 1 || meta["retriever_from"] != "workflow" || s["summary"] != nil || s["title"] != "manual" {
		t.Fatal(s)
	}
	if !strings.HasPrefix(content, "question:workflow "+link+"?timestamp=") || strings.Contains(content, "sign=old") || !strings.HasSuffix(content, unbound+" \nanswer:instructions") || out.Context != strings.Replace(content, " \nanswer:", " answer:", 1) {
		t.Fatal(content, out.Context)
	}
	files := s["files"].([]object)
	if len(files) != 1 || files[0]["id"] != bound || files[0]["extension"] != ".txt" || !strings.Contains(domain.Text(files[0]["source_url"]), "sign=") {
		t.Fatal(files)
	}
	var logs, hits int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM dataset_queries WHERE source_app_id=$1 AND created_by_role='account' AND created_by=$2 AND source='app'", req.Caller.App, c.Account).Scan(&logs); err != nil || logs != 2 {
		t.Fatal(logs, err)
	}
	if err = db.QueryRow(ctx, "SELECT sum(hit_count) FROM document_segments WHERE tenant_id=$1", c.Tenant).Scan(&hits); err != nil || hits != 1 {
		t.Fatal(hits, err)
	}
	req.Mode = "direct"
	req.Datasets = []string{a}
	req.FilterMode = "manual"
	req.Filter = &domain.Filter{Conditions: []domain.Condition{{Name: "version", Operator: "is", Value: 1}}}
	if got, err := c.svc.Retrieve(ctx, req); err != nil || len(got.Sources) > 0 {
		t.Fatal(got, err)
	}
	req.Filter.Conditions[0].Value = 2
	got, err := c.svc.Retrieve(ctx, req)
	if err != nil || len(got.Sources) != 1 || domain.Child(got.Sources[0]["metadata"])["segment_hit_count"] != int32(1) {
		t.Fatal(got, err)
	}
}

func TestExternalAppSource(t *testing.T) {
	c := setup(t)
	c.svc.External = &external{}
	caller := c.caller()
	caller.User, caller.Role = uuid.NewString(), "end-user"
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'service_api','abc')", caller.User, c.Tenant, caller.App)
	tpl := c.JSON("POST", "datasets/external-knowledge-api", object{"name": "service", "settings": object{"api_key": "private-api-key", "endpoint": "https://kb.example/v1"}}, 201)
	d := c.JSON("POST", "datasets/external", object{"name": "costs", "external_knowledge_id": "external", "external_knowledge_api_id": tpl["id"], "external_retrieval_model": object{"top_k": 3}}, 201)
	ds := domain.Text(d["id"])
	r := domain.Search{Caller: caller, Datasets: []string{ds}, Query: "费用", Mode: "multiple", TopK: 2, FilterMode: "manual", Filter: &domain.Filter{Logic: "and"}, RetrieverFrom: "app"}
	got, err := c.svc.Retrieve(t.Context(), r)
	if err != nil || got.Context != "人工费用" || len(got.Sources) != 1 {
		t.Fatal(got, err)
	}
	m := domain.Child(got.Sources[0]["metadata"])
	if m["document_id"] != "" || m["score"] != .75 || m["retriever_from"] != "app" || m["dataset_name"] != "costs" || m["segment_id"] != nil || m["data_source_type"] != "external" || domain.Child(m["doc_metadata"])["doc"] != 42 {
		t.Fatal(m)
	}
	var role string
	if err = c.Storage.PG.QueryRow(t.Context(), "SELECT created_by_role FROM dataset_queries WHERE source_app_id=$1 AND created_by=$2 AND dataset_id=$3", caller.App, caller.User, ds).Scan(&role); err != nil || role != "end_user" {
		t.Fatal(role, err)
	}
	r.ScoreThreshold = .8
	got, err = c.svc.Retrieve(t.Context(), r)
	if err != nil || len(got.Sources) > 0 {
		t.Fatal(got, err)
	}
}

type router struct {
	estimateModel
	t                   *testing.T
	selected, app, user string
	tools               bool
	calls               int
}

func (r *router) Schema(ctx context.Context, m provider.Model) (object, error) {
	if r.tools {
		return object{"features": []any{"tool-call"}}, nil
	}
	return object{"features": []string{}}, nil
}
func (r *router) InvokeLLM(ctx context.Context, req provider.LLMRequest, emit func(provider.Chunk) error) error {
	r.calls++
	if req.App != r.app || req.User != r.user || req.Name != "summary" || req.Parameters["stop"] != nil {
		r.t.Fatalf("call %#v", req)
	}
	var v provider.Chunk
	v.Delta.Usage = object{"total_tokens": 5, "prompt_tokens": 3, "completion_tokens": 2, "total_price": "0.1", "currency": "USD", "latency": 1.5}
	switch {
	case len(req.Messages) == 6:
		if !req.Stream || !strings.Contains(domain.Text(req.Messages[5]["content"]), "version") || !slices.Equal(req.Stop, []string{"end"}) {
			r.t.Fatal(req)
		}
		v.Delta.Message = object{"content": "```json\n" + `{"metadata_map":[{"metadata_field_name":"version","metadata_field_value":2,"comparison_operator":"="},{"metadata_field_name":"unknown","metadata_field_value":1,"comparison_operator":"is"}]}` + "\n```"}
		v.Delta.Usage["total_price"] = "0.03"
	case r.tools:
		if req.Stream || len(req.Tools) != 2 || req.Parameters["temperature"] != .2 {
			r.t.Fatal(req)
		}
		v.Delta.Message = object{"tool_calls": []any{object{"function": object{"name": r.selected}}}}
	default:
		if !req.Stream || !slices.Equal(req.Stop, []string{"Observation:"}) {
			r.t.Fatal(req)
		}
		v.Delta.Message = object{"content": "Thought: choose\nAction:\n```json\n{\"action\":\"" + r.selected + "\"}\n```"}
	}
	return emit(v)
}

func TestAppRetrievalRouterAndUsage(t *testing.T) {
	c := setup(t)
	ctx, key := t.Context(), c.key()
	a, b := c.economy(key, "first"), c.economy(key, "second")
	for _, ds := range []string{a, b} {
		c.call(key, "POST", "/"+ds+"/metadata", object{"type": "number", "name": "version"}, 201)
		for i := 1; i <= 2; i++ {
			doc := c.createText(key, ds, []string{"old", "new"}[i-1], "workflow", nil)
			c.ingest()
			c.refresh()
			pgtest.Exec(t, c.Storage.PG, `UPDATE documents SET doc_metadata=jsonb_build_object('version',$2::int,'unknown',1) WHERE id=$1`, doc, i)
		}
	}
	caller := c.caller()
	g := &router{t: t, selected: b, app: caller.App, user: c.Account, tools: true}
	c.svc.Generator = g
	c.svc.Models = g
	model := &domain.Model{Provider: "test", Name: "summary", Mode: "chat", Parameters: object{"stop": "end"}}
	req := domain.Search{Caller: caller, Mode: "single", Model: model, Datasets: []string{a, b}, Query: "workflow", FilterMode: "automatic", MetadataModel: model}
	out, err := c.svc.Retrieve(ctx, req)
	if err != nil || len(out.Sources) != 1 || out.Usage["total_tokens"] != int64(10) || out.Usage["total_price"] != "0.13" || out.Usage["latency"] != 3.0 || model.Parameters["stop"] != "end" {
		t.Fatal(out, err)
	}
	if meta := domain.Child(out.Sources[0]["metadata"]); meta["dataset_id"] != b || domain.Child(meta["doc_metadata"])["version"] != 2.0 {
		t.Fatal(meta)
	}
	req.FilterMode = "disabled"
	g.tools = false
	g.selected = uuid.NewString()
	got, err := c.svc.Retrieve(ctx, req)
	if err != nil || len(got.Sources) != 0 || got.Usage["total_tokens"] != 5 {
		t.Fatal(got, err)
	}
	g.selected = a
	got, err = c.svc.Retrieve(ctx, req)
	if err != nil || len(got.Sources) != 2 || domain.Child(got.Sources[0]["metadata"])["dataset_id"] != a {
		t.Fatal(got, err)
	}
	req.Datasets = []string{a}
	got, err = c.svc.Retrieve(ctx, req)
	if err != nil || len(got.Sources) != 2 || g.calls != 4 || got.Usage != nil {
		t.Fatal(got, g.calls, err)
	}
}
