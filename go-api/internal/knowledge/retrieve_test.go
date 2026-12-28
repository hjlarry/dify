package knowledge_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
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
