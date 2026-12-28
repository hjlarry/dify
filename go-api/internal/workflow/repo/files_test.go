package repo_test

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	data "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestWorkflowFileAuthority(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	e := execution(t, s)
	job := dispatch(t, s, e)
	root := t.TempDir()
	service := knowledge.Register(nil, &db.Connections{PG: s.Pool}, &accounts.Console{Config: config.Config{SecretKey: "fixture"}}, nil, knowledge.Dependencies{Objects: blob.Local{Root: root}})
	t.Cleanup(service.Close)
	files := &adapter.Files{Job: job, Writer: s, Storage: service.Files}
	author, err := service.Files.Save(ctx, data.Scope{Tenant: e.Owner.Tenant, Account: uuid.NewString()}, data.FileInput{Name: "sample.md", Media: "text/markdown", Data: []byte("hello")}, false)
	if err != nil {
		t.Fatal(err)
	}
	local := engine.Fields{"transfer_method": "local_file", "upload_file_id": author.ID}
	if _, err = files.Resolve(ctx, local, false); !errors.Is(err, data.ErrFile) {
		t.Fatal(err)
	}
	f, err := files.Resolve(ctx, local, true)
	if err != nil || f.Reference != adapter.FileReference(author.ID) || f.Extension != ".md" || f.Type != "document" || !strings.Contains(f.Link(), "/file-preview?") {
		t.Fatal(f, err)
	}
	b, err := files.Load(ctx, f, 5)
	if err != nil || string(b) != "hello" {
		t.Fatal(err, string(b))
	}
	if _, err = files.Load(ctx, f, 4); err == nil {
		t.Fatal("read past limit")
	}
	other := job
	other.Owner.User = uuid.NewString()
	foreign := &adapter.Files{Job: other, Storage: service.Files}
	if _, err = foreign.Load(ctx, f, 5); err == nil {
		t.Fatal("owner grant carried across jobs")
	}
	ref := engine.Fields{"transfer_method": "local_file", "reference": f.Reference, "type": "image"}
	if _, err = files.Resolve(ctx, ref, false); !errors.Is(err, data.ErrType) {
		t.Fatal("false media type", err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE upload_files SET created_by_role='end_user',created_by=$1 WHERE id=$2", other.Owner.User, author.ID)
	delete(ref, "type")
	if _, err = foreign.Resolve(ctx, ref, false); err != nil {
		t.Fatal(err)
	}
	fresh := &adapter.Files{Job: job, Storage: service.Files}
	if _, err = fresh.Resolve(ctx, ref, true); err == nil {
		t.Fatal("foreign end user granted as author")
	}
	tool, err := files.Store(ctx, "result.txt", "text/plain", []byte("output"))
	if err != nil || tool.TransferMethod != "tool_file" || tool.RelatedID() == "" {
		t.Fatal(err, tool)
	}
	b, err = fresh.Load(ctx, tool, 6)
	if err != nil || string(b) != "output" {
		t.Fatal(err)
	}
	uri, err := url.Parse(tool.Link())
	if err != nil {
		t.Fatal(err)
	}
	q := uri.Query()
	_, b, err = service.Files.SignedTool(ctx, filepath.Base(uri.Path), q.Get("timestamp"), q.Get("nonce"), q.Get("sign"))
	if err != nil || string(b) != "output" {
		t.Fatal(err)
	}
	if _, err = foreign.Load(ctx, tool, 10); err == nil {
		t.Fatal("foreign tool file")
	}
	pgtest.Exec(t, s.Pool, "UPDATE tool_files SET agent_run_id=$1 WHERE id=$2", uuid.NewString(), tool.RelatedID())
	if _, err = fresh.Load(ctx, tool, 10); err == nil {
		t.Fatal("private agent file exposed")
	}
	if _, err = files.Resolve(ctx, engine.Fields{"transfer_method": "remote_url", "url": "http://127.0.0.1/hidden"}, false); err == nil {
		t.Fatal("non-public URL")
	}
	if err = s.Finish(ctx, job, endOf(job, "succeeded")); err != nil {
		t.Fatal(err)
	}
	if _, err = files.Store(ctx, "late.txt", "text/plain", []byte("late")); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	saved, err := filepath.Glob(filepath.Join(root, "tools", e.Owner.Tenant, "*"))
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
}
