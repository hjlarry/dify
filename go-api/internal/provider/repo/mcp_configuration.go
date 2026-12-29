package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) MCPConfiguration(ctx context.Context, tenant, id string) (domain.StoredProvider, error) {
	if uuid.Validate(id) != nil || uuid.Validate(tenant) != nil {
		return domain.StoredProvider{}, domain.ErrMissing
	}
	p, err := sqlc.New(s.Pool).MCPConfiguration(ctx, sqlc.MCPConfigurationParams{Tenant: tenant, Tool: id})
	if err != nil {
		return domain.StoredProvider{}, toolError(err)
	}
	return domain.StoredProvider{ID: p.ID, Name: p.Name, Label: p.Name, Icon: p.Icon, Author: p.Author, UploadedIcon: p.Uploaded, UpdatedAt: p.Revision / 1000000,
		MCP: domain.MCPTool{ID: p.ID, Name: p.Name, Server: p.ServerIdentifier, URL: p.ServerUrl, URLHash: p.ServerUrlHash, Mode: p.IdentityMode, Timeout: p.Timeout, ReadTimeout: p.SseReadTimeout,
			Authed: p.Authed, Tools: p.Tools, Headers: p.Headers, Credentials: p.Credentials, Revision: p.Revision}}, nil
}

// SaveMCPConfiguration also guards results of remote discovery. A slow
// response from an old server cannot repopulate tools after a URL change.
func (s *Store) SaveMCPConfiguration(ctx context.Context, sc domain.Scope, p domain.StoredProvider) (string, error) {
	row := p.MCP
	key := p.ID
	if uuid.Validate(sc.Account) != nil || key != "" && uuid.Validate(key) != nil || row.URL == "" || row.URLHash == "" {
		return "", domain.ErrInvalid
	}
	err := s.write(ctx, sc, func(q *sqlc.Queries) error {
		if p.UploadedIcon && p.Icon != "" {
			if uuid.Validate(p.Icon) != nil {
				return domain.ErrInvalid
			}
			_, err := q.LockMCPUpload(ctx, sqlc.LockMCPUploadParams{Tenant: sc.Tenant, Icon: p.Icon})
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrInvalid
			}
			if err != nil {
				return err
			}
		}
		if key == "" {
			var err error
			key, err = q.AddMCPConfiguration(ctx, sqlc.AddMCPConfigurationParams{Tenant: sc.Tenant, Actor: sc.Account, Provider: p.Name, Server: row.Server, Address: row.URL, UrlHash: row.URLHash, Icon: p.Icon, Headers: row.Headers,
				Credentials: row.Credentials, Timeout: row.Timeout, ReadTimeout: row.ReadTimeout, Authed: row.Authed, Tools: row.Tools, Mode: row.Mode})
			return err
		}
		n, err := q.EditMCPConfiguration(ctx, sqlc.EditMCPConfigurationParams{Tenant: sc.Tenant, Tool: key, Provider: p.Name, Server: row.Server, Address: row.URL, UrlHash: row.URLHash, Icon: p.Icon, Headers: row.Headers,
			Credentials: row.Credentials, Timeout: row.Timeout, ReadTimeout: row.ReadTimeout, Authed: row.Authed, Tools: row.Tools, Mode: row.Mode, Revision: row.Revision})
		if err != nil {
			return err
		}
		if n == 0 {
			return domain.ErrCredentialChanged
		}
		return nil
	})
	if err != nil {
		return "", storedToolError(err)
	}
	return key, nil
}

func (s *Store) RemoveMCPConfiguration(ctx context.Context, sc domain.Scope, id string) error {
	if uuid.Validate(id) != nil {
		return domain.ErrMissing
	}
	n, err := sqlc.New(s.Pool).RemoveMCPConfiguration(ctx, sqlc.RemoveMCPConfigurationParams{Tenant: sc.Tenant, Tool: id})
	if err == nil && n == 0 {
		return domain.ErrMissing
	}
	return err
}
