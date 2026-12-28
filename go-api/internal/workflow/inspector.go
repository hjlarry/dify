package workflow

import (
	"context"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (s *Service) Inspect(ctx context.Context, p domain.Principal, v domain.DraftValue) (engine.Fields, error) {
	o := domain.RunOwner{Tenant: p.Tenant, User: p.User, Role: p.Role, App: p.App}
	files := s.files(domain.Job{Execution: domain.Execution{Owner: o, Origin: "debugger"}})
	value, err := engine.RestoreValue(ctx, engine.Kind(v.Kind), []byte(v.Body), files.URL)
	if err != nil {
		return nil, identity.Reject(400, "invalid_param", "The draft variable is unreadable.")
	}
	var download string
	if v.Truncated && !value.Sensitive() && v.OriginalKind != "secret" {
		if v.Upload == "" || files.Storage.Store == nil {
			return nil, identity.Reject(400, "invalid_param", "Missing full variable content.")
		}
		f, err := files.Storage.Store.Upload(ctx, p.Tenant, v.Upload)
		if err != nil || f.Tenant != p.Tenant || f.AgentRun != "" {
			return nil, identity.Reject(400, "invalid_param", "Missing full variable content.")
		}
		download, err = files.Storage.URL(v.Upload, "file", true)
		if err != nil {
			return nil, err
		}
	}
	return usecase.DraftDetail(v, value, download), nil
}
