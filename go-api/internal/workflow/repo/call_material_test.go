package repo_test

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestAgentCallMaterialOwnership(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	upload, tool, other := p.Config.Uploads[0], uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by)
      VALUES($1,$2,'local','key','image.png',200,'png','image/png',$3)`, upload, p.Tenant, p.User)
	pgtest.Exec(t, s.Pool, `INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size,agent_run_id)
      VALUES($1,$2,$3,'key','application/pdf','notes.pdf',10,$4),($5,$2,$3,'key','text/plain','other.txt',10,gen_random_uuid())`, tool, p.User, p.Tenant, p.Native, other)
	refs := []string{tool, engine.FileReference(upload), upload}
	files, err := s.CallMaterials(ctx, p, refs, false)
	if err != nil || len(files) != 2 || files[0].RelatedID() != tool || files[0].Type != "document" || files[1].Type != "image" || files[1].TransferMethod != "local_file" {
		t.Fatal(files, err)
	}
	encoded := "dify-file-ref:" + base64.URLEncoding.EncodeToString([]byte(`{"record_id":"`+upload+`","storage_key":"key"}`))
	for ref, want := range map[string]error{other: domain.ErrMaterialScope, encoded: domain.ErrMaterialReference, "bad": domain.ErrMaterialReference} {
		if _, err = s.CallMaterials(ctx, p, []string{ref}, false); !errors.Is(err, want) {
			t.Fatal(ref, err)
		}
	}
	child := activeChild(t, s, p, target)
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_call_files(id,tenant_id,call_id,file_id,name,mime_type,size,created_at)
    VALUES(gen_random_uuid(),$1,$2,$3,'other.txt','text/plain',10,now())`, p.Tenant, child.ID, other)
	if files, err = s.CallMaterials(ctx, p, []string{other}, false); err != nil || len(files) != 1 {
		t.Fatal("receipt did not grant material", err)
	}
	sibling := p
	sibling.ID = uuid.NewString()
	if _, err = s.CallMaterials(ctx, sibling, []string{other}, false); !errors.Is(err, domain.ErrMaterialScope) {
		t.Fatal("sibling inherited delivery", err)
	}
	pgtest.Exec(t, s.Pool, `DELETE FROM upload_files WHERE id=$1`, upload)
	if _, err = s.CallMaterials(ctx, p, refs, false); !errors.Is(err, domain.ErrMaterialMissing) {
		t.Fatal(err)
	}
	if files, err = s.CallMaterials(ctx, p, refs, true); err != nil || len(files) != 1 || files[0].RelatedID() != tool {
		t.Fatal(files, err)
	}
}
