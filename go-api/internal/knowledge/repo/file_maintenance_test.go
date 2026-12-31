package repo_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOrphanMetadataRecheck(t *testing.T) {
	ctx, db := t.Context(), pgtest.Open(t)
	store := repo.Store{Pool: db, Objects: blob.Local{Root: t.TempDir()}}
	tenant := uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	exec(`INSERT INTO upload_files(tenant_id,storage_type,key,name,size,extension,created_by)
 SELECT $1,'local',name,name,3,'txt',gen_random_uuid() FROM unnest(ARRAY['locked','changed','new-owner','repaired','unowned']) name`, tenant)
	exec(`INSERT INTO message_files(message_id,type,transfer_method,created_by_role,created_by,upload_file_id)
 SELECT gen_random_uuid(),'text','local_file','account',gen_random_uuid(),id FROM upload_files WHERE name='repaired'`)
	plan, err := store.OrphanRecords(ctx)
	if err != nil || len(plan.UploadIDs()) != 5 || len(plan.MessageIDs()) != 1 {
		t.Fatal(err, plan.UploadIDs())
	}
	exec("UPDATE upload_files SET used=true WHERE name='changed'")
	exec(`INSERT INTO accounts(name,email,avatar) SELECT 'User','test@host.test',id::text FROM upload_files WHERE name='new-owner'`)
	exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 SELECT message_id,gen_random_uuid(),gen_random_uuid(),'{}','','[]',0,'',0,'USD','api' FROM message_files`)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SELECT id FROM upload_files WHERE name='locked' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	limited, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	report, err := store.ClearOrphanRecords(limited, plan)
	if err != nil || report.Uploads != 1 || report.Messages != 0 {
		t.Fatal(report, err)
	}
	var n int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM upload_files WHERE name<>'unowned'`).Scan(&n); err != nil || n != 4 {
		t.Fatal(n, err)
	}
}
