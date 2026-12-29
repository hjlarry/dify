package knowledge_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (c *fixture) expire(j domain.Job) {
	pgtest.Exec(c.T, c.Storage.PG, `UPDATE go_knowledge_jobs SET available_at=now()-interval '1 second' WHERE id=$1`, j.ID)
}

func TestIndexRedeliveryAndCleanup(t *testing.T) {
	t.Setenv("KEYWORD_DATA_SOURCE_TYPE", "file")
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.economy(key, "durable")
	doc := c.createText(key, ds, "doc", "earlier text", nil)
	path := "/" + ds + "/documents/" + doc
	j := c.ingest()
	u, err := c.svc.Files.Store.Upload(ctx, c.Tenant, domain.Text(c.readSource(j).Source.Info["upload_file_id"]))
	if err != nil {
		t.Fatal(err)
	}
	old := c.claim("refresh")
	c.expire(old)
	fresh := c.claim("refresh")
	if old.ID != fresh.ID || fresh.Attempt != 2 || old.Lease == fresh.Lease {
		t.Fatal("missing redelivery")
	}
	if err = c.svc.Refresh(ctx, old); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	if err = c.svc.Refresh(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	c.expectText(key, ds, "earlier", "earlier text")
	c.call(key, "POST", path+"/update-by-text", object{"name": "new", "text": "updated segment"}, 200)
	c.ingest()
	c.refresh()
	c.expectText(key, ds, "earlier", "")
	c.expectText(key, ds, "updated", "updated segment")
	first := c.claim("files")
	keys, err := c.svc.Store.DetachUploads(ctx, first)
	if err != nil || len(keys) != 1 || keys[0] != u.Key {
		t.Fatal(keys, err)
	}
	if _, err = c.svc.Files.Store.Upload(ctx, c.Tenant, u.ID); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
	if _, err = c.svc.Files.Bytes(ctx, u); err != nil {
		t.Fatal(err)
	}
	c.expire(first)
	replay := c.claim("files")
	if err = c.svc.CleanFiles(ctx, first); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	if err = c.svc.CleanFiles(ctx, replay); err != nil {
		t.Fatal(err)
	}
	if _, err = c.svc.Files.Objects.Read(ctx, u.Key, 1024); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	c.call(key, "DELETE", path, nil, 204)
	if err = c.svc.Refresh(ctx, c.claim("purge")); err != nil {
		t.Fatal(err)
	}
	c.expectText(key, ds, "updated", "")
	blobKey := keyword.ObjectKey(c.Tenant, ds)
	data, err := c.svc.Files.Objects.Read(ctx, blobKey, 4096)
	table, e := keyword.Decode(data)
	if err != nil || e != nil || len(table) != 0 {
		t.Fatal(err, e, table)
	}
	if err = c.svc.CleanFiles(ctx, c.claim("files")); err != nil {
		t.Fatal(err)
	}
	c.call(key, "DELETE", "/"+ds, nil, 204)
	if err = c.svc.CleanFiles(ctx, c.claim("files")); err != nil {
		t.Fatal(err)
	}
	if _, err = c.svc.Files.Objects.Read(ctx, blobKey, 4096); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestRetainSharedUploads(t *testing.T) {
	c := setup(t)
	ctx, key, db := t.Context(), c.key(), c.Storage.PG
	ds := c.economy(key, "shared")
	doc := c.createText(key, ds, "doc", "kept", nil)
	fileIDs := []string{}
	for _, name := range []string{"plain", "pending", "canonical", "migration", "unowned", "alias", "tenant"} {
		fileIDs = append(fileIDs, upload(t, c, name+".txt", name))
	}
	uri := "dify-file-ref:" + base64.URLEncoding.EncodeToString([]byte(`{"record_id":"`+fileIDs[2]+`"}`))
	pgtest.Exec(t, db, `UPDATE documents SET doc_metadata='{}',data_source_info=(data_source_info::jsonb||jsonb_build_object('other',$2::text,'_pending_upload_cleanup_ids',jsonb_build_array($3::text),'reference',$4::text))::text WHERE id=$1`, doc, fileIDs[0], fileIDs[1], uri)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_staged_uploads(id,tenant_id,upload_file_id,account_id,file_name,content_type,size_bytes,checksum_sha256_base64,expires_at)
 SELECT $1,$2,u.id,u.created_by,u.name,u.mime_type,u.size,'47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=',now()+interval '1 hour' FROM upload_files u WHERE u.id=$3 AND u.tenant_id=$2`, uuid.NewString(), c.Tenant, fileIDs[3])
	pgtest.Exec(t, db, `UPDATE upload_files SET key=(SELECT key FROM upload_files WHERE id=$1) WHERE id=$2`, fileIDs[5], upload(t, c, "extra.txt", "extra"))
	pgtest.Exec(t, db, `UPDATE upload_files SET tenant_id=$2 WHERE id=$1`, fileIDs[6], uuid.NewString())
	data, _ := json.Marshal(object{"files": fileIDs})
	pgtest.Exec(t, db, `INSERT INTO go_knowledge_jobs(tenant_id,dataset_id,kind,details) VALUES ($1,$2,'files',$3)`, c.Tenant, ds, data)
	j := c.claim("files")
	j.Details["detached"] = true
	j.Details["objects"] = []any{"upload_files/other/irrelevant.txt"}
	if err := c.svc.CleanFiles(ctx, j); err != nil {
		t.Fatal(err)
	}
	for i, id := range fileIDs {
		var exists bool
		if err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM upload_files WHERE id=$1)`, id).Scan(&exists); err != nil || exists != (i != 4) {
			t.Fatal(i, exists, err)
		}
	}
}
