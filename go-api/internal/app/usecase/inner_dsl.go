package usecase

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// ImportAsCreator authenticates the designated member independently of any
// console session. Only a new YAML import is allowed through this endpoint.
func (s *Service) ImportAsCreator(ctx context.Context, tenant, email, yaml, name, description string) (domain.ImportResult, error) {
	var result domain.ImportResult
	id, err := uuid.Parse(tenant)
	if err != nil || id.String() != tenant {
		return result, identity.Reject(403, "forbidden", "Workspace membership not found")
	}
	account, err := s.Auth.Accounts.InviteAccount(ctx, tenant, email)
	if err != nil {
		return result, err
	}
	if account.Status != "active" || account.Email != email {
		return result, domain.ErrMissing
	}
	spaces, err := s.Auth.Accounts.Workspaces(ctx, account.ID)
	if err != nil {
		return result, err
	}
	for _, space := range spaces {
		if space.ID != tenant {
			continue
		}
		ctx = identity.WithConsole(ctx, identity.ConsoleSubject{AccountID: account.ID, Workspace: space})
		scope := domain.Scope{Tenant: tenant, Account: account.ID}
		result = domain.NewImport("")
		if yaml == "" {
			return result.Failed("yaml_content is required when import_mode is yaml-content"), nil
		}
		pending := domain.PendingImport{Content: yaml, ImportOptions: domain.ImportOptions{Name: name, Description: description}}
		return s.apply(ctx, scope, pending, result, false, nil)
	}
	return result, identity.Reject(403, "forbidden", "Workspace membership not found")
}
