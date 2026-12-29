package knowledge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type datasetAccess struct {
	commercial.CommunityPorts
	target                   commercial.AccessTarget
	fail, automatic, granted bool
}

func (e *datasetAccess) ResourceWhitelist(_ context.Context, t commercial.AccessTarget, value *bool) (commercial.ResourceWhitelist, error) {
	e.target = t
	e.automatic = *value
	return commercial.ResourceWhitelist{Automatic: *value}, nil
}
func (e *datasetAccess) SyncCreator(_ context.Context, tenant, actor, kind, id string) error {
	if e.target != (commercial.AccessTarget{Tenant: tenant, Actor: actor, Kind: kind, Resource: id}) {
		return errors.New("whitelist must precede grant")
	}
	if e.fail {
		return identity.ErrUnavailable
	}
	e.granted = true
	return nil
}

func TestKnowledgeCreationAccess(t *testing.T) {
	c := setup(t)
	auth := c.Auth
	e := &datasetAccess{}
	auth.Enterprise = e
	auth.Config.RBACEnabled = true
	ctx := identity.WithConsole(t.Context(), identity.ConsoleSubject{AccountID: c.Account, Workspace: identity.Workspace{ID: c.Tenant, Role: "owner"}})
	a := domain.Scope{Tenant: c.Tenant, Account: c.Account, Role: "owner", RBAC: true}
	save := func(name string) (object, error) {
		return c.svc.Save(ctx, a, domain.DatasetChange{Name: &name, Technique: "economy"})
	}
	for _, include := range []bool{false, true} {
		auth.Config.RBACDatasetAutoInclude = include
		e.granted = false
		name := "Creator"
		if include {
			name = "Workspace"
		}
		row, err := save(name)
		if err != nil || e.automatic != include || !e.granted || e.target.Resource != row["id"] {
			t.Fatal(name, row, err)
		}
		job, ok, err := auth.Sessions.ClaimAccessSync(ctx)
		if err != nil || ok != include || ok && (job.Kind != "dataset" || job.Resource != row["id"] || job.Actor != c.Account) {
			t.Fatal(job, ok, err)
		}
		if ok {
			if err = auth.Sessions.SettleAccessSync(ctx, job, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.fail = true
	if _, err := save("Creation failed"); !errors.Is(err, identity.ErrUnavailable) {
		t.Fatal("missing failure", err)
	}
	check := func() {
		t.Helper()
		var total, created, docs int
		err := c.Storage.PG.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE id=$2),(SELECT count(*) FROM documents WHERE tenant_id=$1 AND dataset_id=$2) FROM datasets WHERE tenant_id=$1`, c.Tenant, e.target.Resource).Scan(&total, &created, &docs)
		if err != nil || total != 2 || created != 0 || docs != 0 {
			t.Fatal("creation recovery", total, created, docs, err)
		}
		if _, ok, err := auth.Sessions.ClaimAccessSync(ctx); err != nil || ok {
			t.Fatal("queued failed creation", err)
		}
	}
	check()
	id := e.target.Resource
	file := upload(t, c, "private.txt", "body")
	c.JSON("POST", "datasets/init", object{"data_source": documentSource(file), "indexing_technique": "economy"}, 503)
	if e.target.Resource == id {
		t.Fatal("document initialization did not reach authorization")
	}
	check()
}
