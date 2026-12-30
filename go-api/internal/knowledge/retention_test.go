package knowledge_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestInactiveDatasetRetention(t *testing.T) {
	for _, technique := range []string{"economy", "high_quality"} {
		t.Run(technique, func(t *testing.T) {
			t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "database")
			t.Setenv("VECTOR_STORE", "qdrant")
			c := setup(t)
			ctx, key, db := t.Context(), c.key(), c.Storage.PG
			var ds string
			var v *vectorFixture
			if technique == "high_quality" {
				ds = c.highQuality(key, "vectors")
				v = c.vectors()
			} else {
				ds = c.economy(key, "economy")
			}
			target := domain.InactiveDataset{Tenant: c.Tenant, ID: ds}
			doc := c.createText(key, ds, "news", "archive content", nil)
			ingested := c.ingest()
			c.refresh()
			upload := domain.Text(c.readSource(ingested).Source.Info["upload_file_id"])
			if upload == "" {
				t.Fatal("missing upload")
			}
			cutoff := time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC)
			age := func() {
				pgtest.Exec(t, db, "UPDATE datasets SET created_at=$1::timestamp-interval '1 day' WHERE id=$2", cutoff, ds)
				pgtest.Exec(t, db, "UPDATE documents SET updated_at=$1::timestamp-interval '1 day' WHERE id=$2", cutoff, doc)
				pgtest.Exec(t, db, "UPDATE dataset_queries SET created_at=$1::timestamp WHERE dataset_id=$2", cutoff, ds)
			}
			age()
			eligible := func(n int) {
				t.Helper()
				rows, err := c.svc.Store.InactiveDatasets(ctx, cutoff, "")
				if err != nil || len(rows) != n || n == 1 && rows[0] != target {
					t.Fatal(rows, err)
				}
			}
			check := func(enabled bool, logs, purges int) {
				t.Helper()
				var ok bool
				err := db.QueryRow(ctx, `SELECT d.enabled=$1 AND (SELECT count(*) FROM dataset_auto_disable_logs WHERE document_id=d.id)=$2
                    AND (SELECT count(*) FROM go_knowledge_jobs WHERE document_id=d.id AND kind='purge' AND completed_at IS NULL)=$3
                    AND EXISTS(SELECT FROM upload_files WHERE id=$4)
                    AND EXISTS(SELECT FROM document_segments WHERE document_id=d.id) FROM documents d WHERE id=$5`, enabled, logs, purges, upload, doc).Scan(&ok)
				if err != nil || !ok {
					t.Fatal("unexpected retention", enabled, logs, purges, err)
				}
			}
			eligible(1)
			pgtest.Exec(t, db, "UPDATE documents SET updated_at=$1 WHERE id=$2", cutoff, doc)
			eligible(0)
			age()
			c.recalled(key, ds, "archive")
			eligible(0)
			if err := c.svc.Store.DisableInactiveDataset(ctx, target, cutoff, true); err != nil {
				t.Fatal(err)
			}
			check(true, 0, 0)
			age()
			if err := c.svc.Store.DisableInactiveDataset(ctx, domain.InactiveDataset{Tenant: uuid.NewString(), ID: ds}, cutoff, true); err != nil {
				t.Fatal(err)
			}
			check(true, 0, 0)
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					if err := c.svc.Store.DisableInactiveDataset(ctx, target, cutoff, true); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			check(false, 1, 1)
			eligible(0)
			cleanup := c.claim("purge")
			if err := c.svc.Refresh(ctx, cleanup); err != nil {
				t.Fatal(err)
			}
			check(false, 1, 0)
			if v != nil && len(v.rows) != 0 {
				t.Fatal("vectors retained")
			}
			c.expectText(key, ds, "archive", "")
			enable := func() {
				c.call(key, "PATCH", "/"+ds+"/documents/status/enable", object{"document_ids": []string{doc}}, 200)
			}
			enable()
			c.refresh()
			c.expectText(key, ds, "archive", "archive content")
			age()
			if err := c.svc.Store.DisableInactiveDataset(ctx, target, cutoff, false); err != nil {
				t.Fatal(err)
			}
			check(false, 1, 1)
			enable()
			if err := c.svc.Refresh(ctx, c.claim("purge")); err != nil {
				t.Fatal(err)
			}
			check(true, 1, 0)
			if v != nil && len(v.rows) == 0 {
				t.Fatal("stale purge removed re-enabled vectors")
			}
			c.refresh()
			c.expectText(key, ds, "archive", "archive content")
		})
	}
}

type retentionPlans struct {
	commercial.CommunityPorts
	plan  map[string]string
	calls map[string]int
}

func (p retentionPlans) Subscription(_ context.Context, tenant string, _ bool) (commercial.TenantEntitlements, error) {
	p.calls[tenant]++
	plan, ok := p.plan[tenant]
	if !ok {
		return commercial.TenantEntitlements{}, errors.New("billing unavailable")
	}
	return commercial.TenantEntitlements{Plan: plan, BillingEnabled: true}, nil
}

func TestInactiveDatasetPlans(t *testing.T) {
	c := setup(t)
	ctx, db := t.Context(), c.Storage.PG
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	sandbox, paid, unknown := uuid.NewString(), uuid.NewString(), uuid.NewString()
	plans := retentionPlans{plan: map[string]string{sandbox: "sandbox", paid: "team"}, calls: map[string]int{}}
	c.svc.Auth.Config.Edition = "CLOUD"
	c.svc.Auth.SaaS = plans
	seed := func(tenant, label string, days, n int) {
		t.Helper()
		pgtest.Exec(t, db, `WITH base AS (
            INSERT INTO datasets(tenant_id,name,created_by,indexing_technique,created_at)
            SELECT $1,$2,gen_random_uuid(),'economy',$3 FROM generate_series(1,$4::int)
            RETURNING id,tenant_id,created_by,created_at
        )
        INSERT INTO documents(tenant_id,dataset_id,"position",data_source_type,batch,name,created_from,created_by,indexing_status,enabled,updated_at)
        SELECT tenant_id,id,1,'upload_file','fixture',$2,'web',created_by,'completed',true,created_at FROM base`, tenant, label, now.AddDate(0, 0, -days), n)
	}
	seed(paid, "old", 31, 53)
	seed(sandbox, "free", 8, 4)
	seed(paid, "recent", 15, 2)
	seed(unknown, "no-billing", 18, 2)
	seed(paid, "busy", 41, 1)
	seed(paid, "active", 41, 1)
	seed(sandbox, "threshold", 7, 1)
	pgtest.Exec(t, db, `INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind) SELECT tenant_id,id,'ingest' FROM datasets WHERE name='busy'`)
	pgtest.Exec(t, db, `INSERT INTO documents(tenant_id,dataset_id,"position",data_source_type,batch,name,created_from,created_by,indexing_status,enabled,updated_at)
        SELECT tenant_id,id,2,'upload_file','second','fresh','web',created_by,'completed',true,$1 FROM datasets WHERE name='active'`, now)
	run := func() error { return c.svc.CleanInactiveDatasets(ctx, now.AddDate(0, 0, -30), now.AddDate(0, 0, -7)) }
	if err := run(); err == nil {
		t.Fatal("missed failed plan lookup")
	}
	if plans.calls[sandbox] != 1 || plans.calls[paid] != 1 || plans.calls[unknown] != 1 {
		t.Fatal("plan calls", plans.calls)
	}
	check := func(disabled, logs int) {
		t.Helper()
		var total, count int
		if err := db.QueryRow(ctx, `SELECT count(*),(SELECT count(*) FROM dataset_auto_disable_logs WHERE NOT notified) FROM documents WHERE NOT enabled`).Scan(&total, &count); err != nil || total != disabled || count != logs {
			t.Fatal("disabled, logs", total, count, err)
		}
	}
	check(57, 53)
	var ok bool
	if err := db.QueryRow(ctx, `SELECT bool_and(enabled=(name NOT IN ('old','free'))) FROM documents`).Scan(&ok); err != nil || !ok {
		t.Fatal("disabled wrong workspace", err)
	}
	plans.plan[unknown] = "professional"
	if err := run(); err != nil {
		t.Fatal(err)
	}
	check(57, 53)
	c.svc.Auth.Config.Edition = "COMMUNITY"
	if err := run(); err != nil {
		t.Fatal(err)
	}
	check(61, 53)
}

type inactivityMailer func(to, subject, html string) error

func (f inactivityMailer) Send(_ context.Context, _ string, to, subject, html string) error {
	return f(to, subject, html)
}

func TestInactiveDocumentNotices(t *testing.T) {
	c := setup(t)
	ctx, db := t.Context(), c.Storage.PG
	key := c.key()
	one, two := c.economy(key, "Reports"), c.economy(key, "Reference")
	ownerless, unknown := uuid.NewString(), uuid.NewString()
	plans := retentionPlans{plan: map[string]string{c.Tenant: "team", ownerless: "professional"}, calls: map[string]int{}}
	c.svc.Auth.Config.Edition = "CLOUD"
	c.svc.Auth.Config.ConsoleWebURL = "https://console.example.org/"
	c.svc.Auth.SaaS = plans
	c.svc.Auth.Mail = nil
	pgtest.Exec(t, db, "UPDATE accounts SET interface_language='zh-Hans',email='owner@example.org' WHERE id=$1", c.Account)
	seed := func(tenant, ds string) {
		t.Helper()
		pgtest.Exec(t, db, "INSERT INTO dataset_auto_disable_logs(tenant_id,dataset_id,document_id,notified) VALUES($1,$2,gen_random_uuid(),false)", tenant, ds)
	}
	seed(c.Tenant, one)
	seed(c.Tenant, one)
	seed(c.Tenant, two)
	seed(c.Tenant, uuid.NewString())
	seed(unknown, two)
	seed(ownerless, one)
	for range 52 {
		id := uuid.NewString()
		plans.plan[id] = "sandbox"
		seed(id, one)
	}
	pending := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM dataset_auto_disable_logs WHERE NOT notified").Scan(&n); err != nil || n != want {
			t.Fatalf("pending %d want %d err %v", n, want, err)
		}
	}
	if err := c.svc.NotifyInactiveDocuments(ctx); err != nil {
		t.Fatal(err)
	}
	pending(58)
	deliveries := 0
	c.svc.Auth.Mail = inactivityMailer(func(to, subject, html string) error {
		deliveries++
		if to != "owner@example.org" || !strings.Contains(subject, "自动禁用") || !strings.Contains(html, "https://console.example.org/datasets") {
			t.Fatal(to, subject)
		}
		if deliveries <= 2 {
			if !strings.Contains(html, "Reports：2 篇文档") || !strings.Contains(html, "Reference：1 篇文档") {
				t.Fatal("wrong notice group")
			}
		} else if strings.Contains(html, "Reference") || !strings.Contains(html, "Reports：1 篇文档") {
			t.Fatal("old records replayed")
		}
		switch deliveries {
		case 1:
			return errors.New("delivery unavailable")
		case 2:
			seed(c.Tenant, one)
		}
		return nil
	})
	if err := c.svc.NotifyInactiveDocuments(ctx); err == nil || deliveries != 1 {
		t.Fatal(err, deliveries)
	}
	pending(6)
	if err := c.svc.NotifyInactiveDocuments(ctx); err == nil || deliveries != 2 {
		t.Fatal(err, deliveries)
	}
	pending(3)
	plans.plan[unknown] = "sandbox"
	for range 2 {
		if err := c.svc.NotifyInactiveDocuments(ctx); err != nil {
			t.Fatal(err)
		}
		pending(1)
	}
	if deliveries != 3 {
		t.Fatal(deliveries)
	}
	remaining, err := c.svc.Store.PendingInactivityNotices(ctx, "")
	if err != nil || len(remaining) != 1 || remaining[0] != ownerless {
		t.Fatal(remaining, err)
	}
}
