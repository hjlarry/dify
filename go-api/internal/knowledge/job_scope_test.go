package knowledge_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestIndexJobScope(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	key := c.key()
	ds := c.economy(key, "permissions")
	doc := c.createText(key, ds, "source", "confidential content", nil)
	j := c.claim("ingest")
	raw, _ := json.Marshal(j.Details)
	if strings.Contains(string(raw), key) || strings.Contains(string(raw), "confidential content") {
		t.Fatal("job contains token or text")
	}
	check := func(job domain.Job, want error) {
		t.Helper()
		a, err := c.svc.Store.IndexActor(ctx, job, false)
		if !errors.Is(err, want) {
			t.Fatal(err, want)
		}
		if err == nil && (a.Tenant != c.Tenant || a.Dataset != ds || a.Account != c.Account || a.Role != "owner" || !a.Service()) {
			t.Fatal("unexpected worker principal")
		}
	}
	if j.Document != doc {
		t.Fatal("wrong document")
	}
	check(j, nil)
	for i := range 3 {
		other := j
		switch i {
		case 0:
			other.Lease = uuid.NewString()
		case 1:
			other.Tenant = uuid.NewString()
		case 2:
			other.Document = uuid.NewString()
		}
		check(other, domain.ErrLease)
	}
	c.JSON("POST", "datasets/"+ds+"/api-keys/disable", nil, 200)
	check(j, domain.ErrDisabled)
	c.JSON("POST", "datasets/"+ds+"/api-keys/enable", nil, 200)
	check(j, nil)
	pgtest.Exec(t, c.Storage.PG, `DELETE FROM api_tokens WHERE tenant_id=$1 AND token=$2`, c.Tenant, key)
	check(j, domain.ErrScope)
	if err := c.svc.Store.Finish(ctx, j, nil); err != nil {
		t.Fatal(err)
	}
	check(j, domain.ErrLease)
	file := upload(t, c, "reference.txt", "data")
	c.JSON("POST", "datasets/init", object{"indexing_technique": "economy", "data_source": documentSource(file), "process_rule": customRule()}, 200)
	member := c.claim("ingest")
	a, err := c.svc.Store.IndexActor(ctx, member, false)
	if err != nil || a.Account != c.Account || a.Service() {
		t.Fatal("console member", err)
	}
	pgtest.Exec(t, c.Storage.PG, `DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2`, c.Tenant, c.Account)
	if _, err = c.svc.Store.IndexActor(ctx, member, false); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("removed member", err)
	}
}
