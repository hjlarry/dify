package knowledge_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
