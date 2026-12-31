package adapter

import (
	"errors"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"testing"
)

func TestPGVectoRSPhysicalIDs(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	for _, backend := range []string{"pgvecto-rs", "relyt"} {
		t.Run(backend, func(t *testing.T) {
			k := domain.Index{Backend: backend, Tenant: "workspace", Dataset: "own", Collection: "MixedCase"}
			v := &PGVectoRS{Relyt: backend == "relyt", VectorDatabase: VectorDatabase{pool: db}}
			table, field := `"mixedcase"`, "meta"
			if v.Relyt {
				table, field = `"MixedCase"`, "metadata"
			}
			pgtest.Exec(t, db, "CREATE TABLE "+table+"(id uuid PRIMARY KEY DEFAULT gen_random_uuid(),"+field+` jsonb NOT NULL);
 INSERT INTO `+table+"("+field+`) VALUES
 ('{"dataset_id":"own","doc_id":"current"}'),('{"dataset_id":"own","doc_id":"stale"}'),
 ('{"dataset_id":"foreign","doc_id":"current"}'),('{"dataset_id":"foreign","doc_id":"stale"}')`)
			check := func(n int) {
				t.Helper()
				var count int
				if err := db.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != n {
					t.Fatal(err, count)
				}
			}
			if err := v.VerifyAndPrune(ctx, k, []string{"current", "missing"}); !errors.Is(err, domain.ErrVectorStore) {
				t.Fatal(err)
			}
			check(4)
			if err := v.VerifyAndPrune(ctx, k, []string{"current"}); err != nil {
				t.Fatal(err)
			}
			check(3)
			if err := v.Delete(ctx, k, []string{"current"}); err != nil {
				t.Fatal(err)
			}
			check(2)
			k.Dataset = "foreign"
			if err := v.VerifyAndPrune(ctx, k, []string{"current", "stale"}); err != nil {
				t.Fatal(err)
			}
			if err := v.VerifyAndPrune(ctx, k, nil); err != nil {
				t.Fatal(err)
			}
			check(0)
		})
	}
}
