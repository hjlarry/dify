package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) InsertUpload(ctx context.Context, app string, f domain.Upload) (domain.Upload, error) {
	created, err := sqlc.New(s.Pool).CreateUpload(ctx, sqlc.CreateUploadParams{
		Tenant: f.Tenant, OwnerApp: app, Actor: f.Actor, Role: f.Role, FileID: f.ID, Storage: f.Storage, ObjectKey: f.Key, Name: f.Name, Media: f.Media, Extension: f.Extension,
		Size: int32(f.Size), Digest: f.Digest, Used: f.Used, SourceUrl: f.Source,
	})
	f.Created = created.Time
	return f, missing(err, domain.ErrForbidden)
}
func (s *Store) DiscardUpload(ctx context.Context, f domain.Upload) (bool, error) {
	n, err := sqlc.New(s.Pool).DiscardNewUpload(ctx, sqlc.DiscardNewUploadParams{Tenant: f.Tenant, FileID: f.ID, Actor: f.Actor, ObjectKey: f.Key})
	return n == 1, err
}
func (s *Store) SignedTenant(ctx context.Context, id string) (string, error) {
	if s.Pool == nil || uuid.Validate(id) != nil {
		return "", domain.ErrPreview
	}
	tenant, err := sqlc.New(s.Pool).SignedUploadTenant(ctx, id)
	return tenant, missing(err, domain.ErrPreview)
}
func (s *Store) Upload(ctx context.Context, tenant, id string) (domain.Upload, error) {
	if s.Pool == nil || uuid.Validate(id) != nil || uuid.Validate(tenant) != nil {
		return domain.Upload{}, domain.ErrFile
	}
	r, err := sqlc.New(s.Pool).UploadByTenant(ctx, sqlc.UploadByTenantParams{Tenant: tenant, FileID: id})
	if err != nil {
		return domain.Upload{}, missing(err, domain.ErrFile)
	}
	return domain.Upload{ID: r.ID, Tenant: r.Tenant, Actor: r.Actor, Role: r.CreatedByRole, Key: r.ObjectKey, Storage: r.StorageType, Name: r.Name, Extension: r.Extension,
		Digest: r.Digest, Media: r.Media, Size: int64(r.Size), Created: r.CreatedAt.Time, Used: r.Used, Source: r.SourceUrl}, nil
}

func (s *Store) SignedToolTenant(ctx context.Context, id string) (string, error) {
	if s.Pool == nil || uuid.Validate(id) != nil {
		return "", domain.ErrFile
	}
	tenant, err := sqlc.New(s.Pool).SignedToolTenant(ctx, id)
	return tenant, missing(err, domain.ErrFile)
}
func (s *Store) ToolFile(ctx context.Context, tenant, id string) (domain.Upload, error) {
	if s.Pool == nil || uuid.Validate(tenant) != nil || uuid.Validate(id) != nil {
		return domain.Upload{}, domain.ErrFile
	}
	f, err := sqlc.New(s.Pool).ToolFileByTenant(ctx, sqlc.ToolFileByTenantParams{Tenant: tenant, FileID: id})
	if err != nil {
		return domain.Upload{}, missing(err, domain.ErrFile)
	}
	return domain.Upload{ID: f.ID, Tenant: tenant, Key: f.FileKey, Actor: f.Actor, Conversation: f.Conversation, AgentRun: f.AgentRun, Media: f.Mimetype, Source: f.SourceUrl, Name: f.Name, Size: int64(f.Size)}, nil
}
func (s *Store) ContentGrants(ctx context.Context, tenant string, uploads, tools []string) ([]string, []string, error) {
	r, err := sqlc.New(s.Pool).ContentFileGrants(ctx, sqlc.ContentFileGrantsParams{Tenant: tenant, Uploads: list(uploads), Tools: list(tools)})
	return r.Uploads, r.Tools, err
}

func (s *Store) MessageUpload(ctx context.Context, tenant, app, id string) (domain.Upload, error) {
	if uuid.Validate(tenant) != nil || uuid.Validate(app) != nil || uuid.Validate(id) != nil {
		return domain.Upload{}, domain.ErrMessageFile
	}
	r, err := sqlc.New(s.Pool).MessageUpload(ctx, sqlc.MessageUploadParams{Tenant: tenant, App: app, FileID: id})
	if err != nil {
		return domain.Upload{}, missing(err, domain.ErrMessageFile)
	}
	if r.Access == "denied" {
		return domain.Upload{}, domain.ErrMessageFileDenied
	}
	if r.Access != "ok" {
		return domain.Upload{}, domain.ErrMessageFile
	}
	return domain.Upload{Tenant: tenant, ID: id, Name: r.Name, Size: int64(r.Size), Key: r.ObjectKey, Media: r.Media, Extension: r.Extension}, nil
}

func (s *Store) WorkspaceLogo(ctx context.Context, tenant string) (domain.Upload, error) {
	if uuid.Validate(tenant) != nil || s.Pool == nil {
		return domain.Upload{}, domain.ErrPreview
	}
	raw, err := sqlc.New(s.Pool).WorkspaceLogoConfig(ctx, tenant)
	if err != nil {
		return domain.Upload{}, missing(err, domain.ErrPreview)
	}
	var settings struct {
		Logo string `json:"replace_webapp_logo"`
	}
	if json.Unmarshal([]byte(raw), &settings) != nil || settings.Logo == "" {
		return domain.Upload{}, domain.ErrPreview
	}
	return s.Upload(ctx, tenant, settings.Logo)
}
