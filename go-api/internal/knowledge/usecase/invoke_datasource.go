package usecase

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// DatasourceInvocation carries a reference only. Credentials and plugin
// identifiers are resolved by the server within the authenticated workspace.
type DatasourceInvocation struct {
	Provider, Name, Kind, Credential, Operation string
	Input                                       domain.Object
}

func (s *Service) InvokeDatasource(ctx context.Context, tenant, user string, in DatasourceInvocation, emit func(domain.Object) error) error {
	id, err := provider.ParseID(in.Provider)
	if err != nil || uuid.Validate(in.Credential) != nil || user == "" || s.SourcePlugins == nil {
		return domain.ErrSourceCredential
	}
	plugin, err := s.SourcePlugins.Datasource(ctx, tenant, id)
	if err != nil || plugin.ID != id || plugin.Identifier == "" || !plugin.Declares(in.Kind, in.Name) {
		return domain.ErrSourceUnavailable
	}
	p := sourceProvider(id)
	// A stored binding is tenant-scoped. A runtime end user is not a Console
	// account and must not impersonate the OAuth owner when refreshing.
	a := domain.Scope{Tenant: tenant}
	row, err := s.Store.SourceCredential(ctx, a, p, in.Credential, true)
	d := provider.Dispatch{Tenant: tenant, ID: id, Identifier: plugin.Identifier, Credentials: provider.Credentials{}}
	switch {
	case err == nil && row.ID != "":
		d, err = s.openSourceCredential(ctx, a, p, true, row, plugin)
		if err != nil {
			return err
		}
	case errors.Is(err, domain.ErrSourceCredential) && len(plugin.Schema("api-key")) == 0 && len(plugin.Schema("oauth2")) == 0:
		// A public datasource may have no persisted credential to resolve.
	default:
		return domain.ErrSourceCredential
	}
	if len(plugin.Schema("api-key")) > 0 && len(d.Credentials) == 0 {
		return domain.ErrSourceCredential
	}
	d.User = user
	if in.Operation == provider.DatasourceValidate {
		d.Credentials, err = plugin.ValidationCredentials(d.Credentials)
		if err != nil {
			return domain.ErrSourceValidation
		}
		if err := s.SourcePlugins.ValidateDatasource(ctx, d); err != nil {
			return err
		}
		return emit(domain.Object{"result": true})
	}
	return s.SourcePlugins.InvokeDatasource(ctx, provider.DatasourceRequest{Dispatch: d, Datasource: in.Name, Operation: in.Operation, Input: in.Input}, emit)
}
