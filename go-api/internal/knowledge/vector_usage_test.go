package knowledge_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type billingRefresh struct {
	commercial.SaaSPort
	tenant          string
	calls, failures int
}

func (p *billingRefresh) VectorSpace(_ context.Context, tenant string, bypass bool) (commercial.Quota, error) {
	p.calls++
	if !bypass || tenant != p.tenant {
		panic("incorrect refresh scope")
	}
	if p.calls <= p.failures {
		return commercial.Quota{}, errors.New("sensitive upstream detail")
	}
	return commercial.Quota{}, nil
}

func TestBillingRefreshAfterPurge(t *testing.T) {
	c := setup(t)
	ctx, db := t.Context(), c.Storage.PG
	billing := &billingRefresh{SaaSPort: c.Auth.SaaS, tenant: c.Tenant, failures: 4}
	c.Auth.SaaS = billing
	var log bytes.Buffer
	worker := usecase.Worker{Service: c.svc, Logger: slog.New(slog.NewTextHandler(&log, nil))}
	run := func(want bool) {
		t.Helper()
		if worked, err := worker.RunOnce(ctx); err != nil || worked != want {
			t.Fatal(worked, err)
		}
	}
	ds := uuid.NewString()
	purge := func(count int, details string) {
		t.Helper()
		pgtest.Exec(t, db, `INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,document_id,kind,details)
            SELECT $1,$2,gen_random_uuid(),'purge',$3::jsonb FROM generate_series(1,$4::int)`, c.Tenant, ds, details, count)
		for range count {
			run(true)
		}
	}
	count := func(want int, kind string) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM go_knowledge_jobs WHERE tenant_id=$1 AND kind=$2", c.Tenant, kind).Scan(&n); err != nil || n != want {
			t.Fatal(kind, n, err)
		}
	}
	for _, edition := range []string{"COMMUNITY", "ENTERPRISE"} {
		c.Auth.Config.Edition = edition
		purge(1, "{}")
		run(false)
	}
	c.Auth.Config.Edition = "CLOUD"
	purge(1, `{"auto_disable":true}`)
	purge(1, `{"settings":true}`)
	run(false)
	purge(2, `{"files":["`+uuid.NewString()+`"]}`)
	count(0, "purge")
	count(1, "vector_usage")
	count(2, "files")
	if billing.calls != 0 {
		t.Fatal("billing before cleanup committed")
	}
	for i, delay := range []int{30, 60, 120} {
		run(true)
		var n int
		var seconds float64
		var reason string
		err := db.QueryRow(ctx, `SELECT attempt,extract(epoch FROM available_at-now()),last_error
              FROM go_knowledge_jobs WHERE kind='vector_usage' AND lease IS NULL`).Scan(&n, &seconds, &reason)
		if err != nil || n != i+1 || billing.calls != i+1 || seconds <= float64(delay)-5 || seconds > float64(delay) || strings.Contains(reason, "sensitive") {
			t.Fatal(err, n, seconds, billing.calls)
		}
		if i == 0 {
			run(true)
			run(true)
			count(0, "files")
		}
		run(false)
		pgtest.Exec(t, db, "UPDATE go_knowledge_jobs SET available_at=now() WHERE kind='vector_usage'")
	}
	run(true)
	run(false)
	count(0, "vector_usage")
	if billing.calls != 4 || strings.Contains(log.String(), "sensitive") || !strings.Contains(log.String(), "exhausted") {
		t.Fatal("bad failure handling", billing.calls)
	}
	purge(1, "{}")
	run(true)
	run(false)
	if billing.calls != 5 {
		t.Fatal("new refresh did not recover", billing.calls)
	}
}
