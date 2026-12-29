package adapter_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type queryStore struct {
	usecase.Uploads
	data domain.Upload
}

func (s *queryStore) Upload(context.Context, string, string) (domain.Upload, error) {
	return s.data, nil
}
func (s *queryStore) ToolFile(context.Context, string, string) (domain.Upload, error) {
	return s.data, nil
}

func TestWorkflowQueryImage(t *testing.T) {
	c := domain.Caller{Tenant: uuid.NewString(), User: uuid.NewString(), Role: "end-user", App: uuid.NewString()}
	s := &queryStore{data: domain.Upload{ID: uuid.NewString(), Tenant: c.Tenant, Actor: c.User, Role: "end_user", Media: "image/png", Size: 12}}
	f := &adapter.Files{Storage: usecase.Files{Store: s, Preview: crypto.Preview{Secret: "key"}}}
	f.Job.Owner = run.RunOwner{Tenant: c.Tenant, User: c.User, Role: c.Role, App: c.App}
	img := engine.File{Reference: engine.FileReference(s.data.ID), Type: "image", MIMEType: "image/gif", Size: 5}
	check := func(method string, allowed bool) {
		t.Helper()
		img.TransferMethod = method
		got, err := f.QueryImage(t.Context(), c, img)
		if (err == nil) != allowed || allowed && (got.Size != 12 || got.Media != "image/png" || got.Grant == "" || got.Upload != s.data.ID) {
			t.Fatal("image scope", method, err)
		}
	}
	for _, method := range []string{"tool_file", "local_file", "datasource_file", "remote_url"} {
		check(method, true)
	}
	s.data.Actor = uuid.NewString()
	check("local_file", false)
	check("tool_file", false)
	s.data.Role = "account"
	check("local_file", false)
	f.Job.DefaultUploads = []string{s.data.ID}
	check("local_file", true)
	check("tool_file", false)
	img.Reference = ""
	check("remote_url", false)
}
