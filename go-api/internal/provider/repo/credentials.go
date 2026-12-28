package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Edit(ctx context.Context, scope domain.Scope, e domain.Edit) (string, error) {
	id := e.ID
	err := s.write(ctx, scope, func(q *sqlc.Queries) error {
		current, err := read(ctx, q, scope)
		if err != nil {
			return err
		}
		name, err := e.Validate(current)
		if err != nil {
			return err
		}
		key, tenant := e.Target, scope.Tenant
		binding, exists := current.Custom[key]
		switch e.Action {
		case domain.Create:
			if key.Model == "" {
				id, err = q.AddProviderCredential(ctx, sqlc.AddProviderCredentialParams{Tenant: tenant, Provider: key.Provider.String(), Name: name, Config: e.Encrypted})
			} else {
				id, err = q.AddModelCredential(ctx, sqlc.AddModelCredentialParams{Tenant: tenant, Provider: key.Provider.String(), Model: key.Model, ModelType: key.Type, Name: name, Config: e.Encrypted})
			}
			if err != nil {
				return err
			}
			if exists && (key.Model != "" || binding.CredentialID != "") {
				return nil
			}
			return selectKey(ctx, q, tenant, key, binding, id)
		case domain.Update:
			var n int64
			if key.Model == "" {
				n, err = q.UpdateProviderCredential(ctx, sqlc.UpdateProviderCredentialParams{Tenant: tenant, ID: id, Name: name, Config: e.Encrypted, Previous: e.Previous})
			} else {
				n, err = q.UpdateModelCredential(ctx, sqlc.UpdateModelCredentialParams{Tenant: tenant, ID: id, Name: name, Config: e.Encrypted, Previous: e.Previous})
			}
			return checkWrite(n, err)
		case domain.Activate, domain.AddModel:
			if !exists && e.Action == domain.Activate {
				return domain.ErrMissing
			}
			return selectKey(ctx, q, tenant, key, binding, id)
		case domain.Remove:
			return removeKey(ctx, q, tenant, key, binding, id, len(current.Saved[key]))
		case domain.RemoveModel:
			if !exists {
				return nil
			}
			return q.DropModelBinding(ctx, sqlc.DropModelBindingParams{Tenant: tenant, ID: binding.ID})
		}
		return domain.ErrInvalid
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func checkWrite(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrCredentialChanged
	}
	return nil
}

func selectKey(ctx context.Context, q *sqlc.Queries, tenant string, t domain.Target, b domain.Binding, credential string) error {
	if t.Model != "" {
		if b.ID == "" {
			return q.AddModelBinding(ctx, sqlc.AddModelBindingParams{Tenant: tenant, Provider: t.Provider.String(), Model: t.Model, ModelType: t.Type, Credential: credential})
		}
		return checkWrite(q.ChangeModelBinding(ctx, sqlc.ChangeModelBindingParams{Tenant: tenant, ID: b.ID, Credential: credential}))
	}
	var err error
	if b.ID == "" {
		err = q.AddProviderBinding(ctx, sqlc.AddProviderBindingParams{Tenant: tenant, Provider: t.Provider.String(), Credential: credential})
	} else {
		err = checkWrite(q.ChangeProviderBinding(ctx, sqlc.ChangeProviderBindingParams{Tenant: tenant, ID: b.ID, Credential: credential}))
	}
	if err != nil {
		return err
	}
	return prefer(ctx, q, tenant, t.Provider, "custom")
}

func removeKey(ctx context.Context, q *sqlc.Queries, tenant string, t domain.Target, b domain.Binding, id string, count int) error {
	if t.Model != "" {
		if err := checkWrite(q.DropModelCredential(ctx, sqlc.DropModelCredentialParams{Tenant: tenant, ID: id})); err != nil {
			return err
		}
		if b.ID == "" {
			return nil
		}
		if count == 1 {
			return q.DropModelBinding(ctx, sqlc.DropModelBindingParams{Tenant: tenant, ID: b.ID})
		}
		if b.CredentialID == id {
			return selectKey(ctx, q, tenant, t, b, "")
		}
		return nil
	}
	if err := checkWrite(q.DropProviderCredential(ctx, sqlc.DropProviderCredentialParams{Tenant: tenant, ID: id})); err != nil {
		return err
	}
	if err := q.DropProviderGrants(ctx, sqlc.DropProviderGrantsParams{Tenant: tenant, ID: id}); err != nil {
		return err
	}
	if b.ID == "" {
		return nil
	}
	// The actor's credential listing may omit other members' private keys.
	remaining, err := q.HasProviderCredentials(ctx, sqlc.HasProviderCredentialsParams{Tenant: tenant, Names: t.Provider.Names()})
	if err != nil {
		return err
	}
	if !remaining {
		err = q.DropProviderBinding(ctx, sqlc.DropProviderBindingParams{Tenant: tenant, ID: b.ID})
	} else if b.CredentialID == id {
		err = checkWrite(q.ChangeProviderBinding(ctx, sqlc.ChangeProviderBindingParams{Tenant: tenant, ID: b.ID}))
	} else {
		return nil
	}
	if err != nil {
		return err
	}
	return prefer(ctx, q, tenant, t.Provider, "system")
}
