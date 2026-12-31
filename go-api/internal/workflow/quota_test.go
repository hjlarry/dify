package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	model "github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type llmPool struct {
	commercial.CommunityPorts
	plan, tenant                string
	subscriptionErr, balanceErr error
	balance                     commercial.Balance
	buckets                     []string
	reservations                []commercial.QuotaRequest
	settlements                 []commercial.UsageReport
}

func (p *llmPool) Subscription(_ context.Context, tenant string, excludeVectorSpace bool) (commercial.TenantEntitlements, error) {
	if tenant != p.tenant || !excludeVectorSpace {
		return commercial.TenantEntitlements{}, errors.New("unexpected subscription scope")
	}
	return commercial.TenantEntitlements{Plan: p.plan}, p.subscriptionErr
}
func (p *llmPool) Balance(_ context.Context, tenant, bucket string) (commercial.Balance, error) {
	if tenant != p.tenant {
		return commercial.Balance{}, errors.New("different workspace")
	}
	p.buckets = append(p.buckets, bucket)
	return p.balance, p.balanceErr
}
func (p *llmPool) Reserve(_ context.Context, r commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	p.reservations = append(p.reservations, r)
	return commercial.QuotaCheckResult{Allowed: true, ReservationID: "held-" + r.RequestID}, nil
}
func (p *llmPool) ReportUsage(_ context.Context, r commercial.UsageReport) error {
	p.settlements = append(p.settlements, r)
	return nil
}

func TestLLMUsageAndQuota(t *testing.T) {
	tenant := uuid.NewString()
	var verified atomic.Bool
	var calls atomic.Int32
	verified.Store(true)
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/models":
			decl := engine.Fields{"provider_credential_schema": engine.Fields{"credential_form_schemas": []any{}}, "provider": "openai", "supported_model_types": []string{"llm"}, "models": []engine.Fields{{"model": "test-chat", "model_type": "llm"}, {"model": "free-chat", "model_type": "llm"}, {"model": "denied", "model_type": "llm"}}}
			mock.Reply(w, []engine.Fields{{"tenant_id": tenant, "provider": "openai", "plugin_id": "langgenius/openai", "plugin_unique_identifier": "langgenius/openai:1.0.0@unit", "declaration": decl, "installation_source": "marketplace"}})
		case "management/fetch/manifest":
			mock.Reply(w, engine.Fields{"verified": verified.Load()})
		case "dispatch/llm/invoke":
			calls.Add(1)
			if c.Body["data"].(engine.Fields)["credentials"].(engine.Fields)["openai_api_key"] != "managed-secret" {
				t.Error("incorrect credentials")
			}
			mock.Model(w, c)
		default:
			if !mock.Model(w, c) {
				t.Error(c.Path)
			}
		}
	})
	for _, key := range []string{"TRIAL", "PAID"} {
		t.Setenv("HOSTED_OPENAI_"+key+"_ENABLED", "true")
		t.Setenv("HOSTED_OPENAI_"+key+"_MODELS", "test-chat,free-chat")
	}
	t.Setenv("HOSTED_OPENAI_API_KEY", "managed-secret")
	t.Setenv("HOSTED_MODEL_CREDIT_CONFIG", "test-chat:3, free-chat:0, denied:0")
	billing := &llmPool{tenant: tenant, plan: "sandbox", balance: commercial.Balance{Quota: 5, Usage: 2}}
	pg := pgtest.Open(t)
	pgtest.Exec(t, pg, `INSERT INTO providers(tenant_id,provider_name,provider_type,quota_type,quota_limit,quota_used,is_valid) VALUES($1,'openai','system','paid',1000,0,true)`, tenant)
	cfg := config.Config{BillingEnabled: true, PluginDaemonURL: daemon.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second}
	svc, client, err := provider.Register(nil, &db.Connections{PG: pg}, &accounts.Console{Config: cfg, SaaS: billing}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	owner := domain.RunOwner{Tenant: tenant, User: uuid.NewString(), Role: "end-user", App: uuid.NewString(), Workflow: uuid.NewString(), Run: uuid.NewString(), Mode: "workflow"}
	id, _ := model.ParseID("openai")
	resolve := usecase.BindModel(owner, svc)
	ctx := t.Context()
	plan, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"m","data":{"type":"llm","model":{"name":"test-chat","provider":"openai","mode":"chat","credentials":{"api_key":"injected"}},"prompt_template":[{"role":"user","text":"Hi"}]}},{"id":"end","data":{"type":"end","outputs":[{"variable":"reply","value_selector":["m","text"]}]}}],"edges":[{"source":"s","target":"m"},{"source":"m","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	rt := nodes.Runtime{Owner: owner, Models: nodes.ModelRuntime{Resolve: resolve, Client: client}}
	for i, bucket := range []string{"trial", "paid"} {
		if i > 0 {
			billing.plan = "professional"
			rt.Owner.Run = uuid.NewString()
		}
		run := rt.Engine()
		out, err := run.Run(ctx, plan, engine.NewPool(), nil)
		if err != nil || out.Status != engine.Succeeded || out.Usage != (engine.Usage{Prompt: 5, Completion: 2, Total: 7}) || out.Outputs["reply"] != "hello world" {
			t.Fatal(out, err)
		}
		if len(billing.settlements) != i+1 || len(billing.reservations) != i+1 || billing.buckets[i] != bucket {
			t.Fatal(billing)
		}
		q, r := billing.reservations[i], billing.settlements[i]
		if r.ReservationID != "held-"+q.RequestID || q.Bucket != bucket || r.Bucket != bucket || q.Amount != 3 || r.ActualAmount != 3 || r.Meta["app_type"] != "workflow" || r.Meta["created_by"] != "app" {
			t.Fatal(q, r)
		}
	}
	if billing.reservations[0].RequestID == billing.reservations[1].RequestID {
		t.Fatal("invocations shared a charge")
	}
	billing.balance.Usage = 5
	get := func(name string) (model.Model, error) {
		return resolve(ctx, model.Target{Provider: id, Type: "llm", Model: name})
	}
	if _, err := get("test-chat"); !errors.Is(err, commercial.ErrQuotaExceeded) {
		t.Fatal(err)
	}
	if m, err := get("free-chat"); err != nil || m.Cost != nil {
		t.Fatal(err)
	}
	if _, err := get("denied"); err == nil {
		t.Fatal("not in deployment allowlist")
	}
	w, err := svc.Workspace(ctx, model.Scope{Tenant: tenant})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(w.List("llm", false))
	if err != nil || strings.Contains(string(b), "managed-secret") || !strings.Contains(string(b), "credits") {
		t.Fatal("invalid hosted projection", err)
	}
	for _, fault := range []*error{&billing.subscriptionErr, &billing.balanceErr} {
		*fault = commercial.ErrBillingUnavailable
		unavailable, err := svc.Workspace(ctx, model.Scope{Tenant: tenant})
		if err != nil || len(unavailable.Config.System) != 0 {
			t.Fatal("hosted models should be disabled on a billing outage", err)
		}
		if _, err := get("free-chat"); err == nil || len(billing.reservations) != 2 || calls.Load() != 2 {
			t.Fatal("an unavailable pool was used", err)
		}
		*fault = commercial.ErrInvalidQuota
		if _, err := svc.Workspace(ctx, model.Scope{Tenant: tenant}); !errors.Is(err, commercial.ErrInvalidQuota) {
			t.Fatal(err)
		}
		*fault = nil
	}
	// A custom account credential must neither reserve platform credits
	// nor depend on balance availability.
	pgtest.Exec(t, pg, `WITH credential AS (
 INSERT INTO provider_credentials(tenant_id,provider_name,credential_name,encrypted_config) VALUES($1,'openai','custom','{}') RETURNING id
) INSERT INTO providers(tenant_id,provider_name,provider_type,is_valid,credential_id) SELECT $1,'openai','custom',true,id FROM credential`, tenant)
	pgtest.Exec(t, pg, "INSERT INTO tenant_preferred_model_providers(tenant_id,provider_name,preferred_provider_type) VALUES($1,'openai','system')", tenant)
	for _, fault := range []*error{&billing.subscriptionErr, &billing.balanceErr} {
		*fault = commercial.ErrBillingUnavailable
		custom, err := svc.Workspace(ctx, model.Scope{Tenant: tenant})
		if err != nil || custom.Config.Preferred[id] != "system" || len(custom.Config.Custom) == 0 || len(custom.Config.System) != 0 {
			t.Fatal("missing custom credential during outage", err)
		}
		if m, err := get("test-chat"); err != nil || m.Cost != nil || m.Credentials["openai_api_key"] != nil {
			t.Fatal("custom credential was not selected", err)
		}
		*fault = nil
	}
	pgtest.Exec(t, pg, "DELETE FROM tenant_preferred_model_providers WHERE tenant_id=$1", tenant)
	billing.plan = ""
	if m, err := get("test-chat"); err != nil || m.Cost != nil || m.Credentials["openai_api_key"] != nil {
		t.Fatal("unexpected hosted dependency", err)
	}
	pgtest.Exec(t, pg, `DELETE FROM providers WHERE tenant_id=$1 AND provider_type='custom'`, tenant)
	if _, err := get("test-chat"); !errors.Is(err, commercial.ErrInvalidQuota) {
		t.Fatal(err)
	}
	billing.plan = "professional"
	verified.Store(false)
	if _, err := get("free-chat"); err == nil || calls.Load() != 2 {
		t.Fatal("unverified plugin used deployment credential")
	}
}
