package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CustomAPI(ctx context.Context, tenant, name string) (domain.StoredProvider, error) {
	p, err := sqlc.New(s.Pool).CustomAPITool(ctx, sqlc.CustomAPIToolParams{Tenant: tenant, Provider: name})
	if err != nil {
		return domain.StoredProvider{}, toolError(err)
	}
	return domain.StoredProvider{ID: p.ID, Name: p.Name, Label: p.Name, Icon: p.Icon, Author: p.Author, Description: p.Description, Labels: p.Labels,
		API: domain.APITool{Name: p.Name, Schema: p.Schema, SchemaType: p.SchemaTypeStr, Tools: p.ToolsStr, Credentials: p.CredentialsStr, Privacy: p.PrivacyPolicy, Disclaimer: p.CustomDisclaimer, Description: p.Description}}, nil
}

func (s *Store) SaveAPI(ctx context.Context, sc domain.Scope, row domain.StoredProvider, previous *domain.StoredProvider) error {
	if row.Name == "" || uuid.Validate(sc.Account) != nil || previous != nil && uuid.Validate(previous.ID) != nil {
		return domain.ErrInvalid
	}
	a := row.API
	err := s.write(ctx, sc, func(q *sqlc.Queries) error {
		var key string
		if previous == nil {
			var err error
			key, err = q.CreateCustomAPITool(ctx, sqlc.CreateCustomAPIToolParams{Tenant: sc.Tenant, Actor: sc.Account, Provider: row.Name, Icon: row.Icon,
				Document: a.Schema, Kind: a.SchemaType, Description: row.Description, Operations: a.Tools, Sealed: a.Credentials, Privacy: a.Privacy, Disclaimer: a.Disclaimer})
			if err != nil {
				return err
			}
		} else {
			key = previous.ID
			n, err := q.UpdateCustomAPITool(ctx, sqlc.UpdateCustomAPIToolParams{Tenant: sc.Tenant, Provider: row.Name, Icon: row.Icon,
				Document: a.Schema, Kind: a.SchemaType, Description: row.Description, Operations: a.Tools, Sealed: a.Credentials, Privacy: a.Privacy, Disclaimer: a.Disclaimer,
				Tool: key, Original: previous.Name, Previous: previous.API.Credentials})
			if err != nil {
				return err
			}
			if n == 0 {
				return domain.ErrCredentialChanged
			}
		}
		return replaceToolLabels(ctx, q, "api", key, row.Labels)
	})
	return storedToolError(err)
}

func (s *Store) RemoveAPI(ctx context.Context, sc domain.Scope, name string) error {
	return s.write(ctx, sc, func(q *sqlc.Queries) error {
		key, err := q.RemoveCustomAPITool(ctx, sqlc.RemoveCustomAPIToolParams{Tenant: sc.Tenant, Provider: name})
		if err != nil {
			return toolError(err)
		}
		return replaceToolLabels(ctx, q, "api", key, nil)
	})
}
