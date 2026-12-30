package repo

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) DeploymentUser(ctx context.Context, r domain.FileGrantRequest) (domain.DeploymentUser, error) {
	owner := domain.DeploymentUser{Tenant: r.Tenant, App: r.App}
	if uuid.Validate(r.Tenant) != nil || uuid.Validate(r.App) != nil {
		return owner, domain.ErrGrantApp
	}
	session, external := r.Session()
	lookup := sqlc.DeploymentUserParams{Tenant: r.Tenant, App: r.App, Session: session}
	id, err := sqlc.New(s.Pool).DeploymentUser(ctx, lookup)
	if errors.Is(err, pgx.ErrNoRows) {
		err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
			q := sqlc.New(tx)
			if _, err := q.LockFileGrantApp(ctx, sqlc.LockFileGrantAppParams{Tenant: r.Tenant, App: r.App}); err != nil {
				return missing(err, domain.ErrGrantApp)
			}
			var readErr error
			id, readErr = q.DeploymentUser(ctx, lookup)
			if !errors.Is(readErr, pgx.ErrNoRows) {
				return readErr
			}
			id, readErr = q.AddDeploymentUser(ctx, sqlc.AddDeploymentUserParams{Tenant: r.Tenant, App: r.App, Session: session, ExternalID: external, Anonymous: r.Anonymous})
			return readErr
		})
	}
	owner.User = id
	return owner, err
}

func (s *Store) DeploymentUserExists(ctx context.Context, user domain.DeploymentUser) (bool, error) {
	return sqlc.New(s.Pool).DeploymentUserExists(ctx, sqlc.DeploymentUserExistsParams{Tenant: user.Tenant, App: user.App, Owner: user.User})
}

func (s *Store) DeploymentFiles(ctx context.Context, user domain.DeploymentUser, refs []domain.GrantFileRef) (map[domain.GrantFileRef]domain.GrantedFile, error) {
	args := sqlc.DeploymentFilesParams{Tenant: user.Tenant, Owner: user.User}
	result := make(map[domain.GrantFileRef]domain.GrantedFile, len(refs))
	for _, ref := range refs {
		id, err := uuid.Parse(ref.ID)
		if err != nil || id.String() != ref.ID {
			continue
		}
		switch ref.Kind {
		case "upload":
			args.Uploads = append(args.Uploads, ref.ID)
		case "tool":
			args.Tools = append(args.Tools, ref.ID)
		}
	}
	if len(args.Tools)+len(args.Uploads) == 0 {
		return result, nil
	}
	rows, err := sqlc.New(s.Pool).DeploymentFiles(ctx, args)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		ref := domain.GrantFileRef{ID: row.ID, Kind: row.Kind}
		file := domain.GrantedFile{GrantFileRef: ref, Name: row.Name, Size: row.Size, Extension: row.Extension}
		if ref.Kind == "tool" {
			file.Extension = strings.ToLower(strings.TrimPrefix(path.Ext(strings.TrimLeft(path.Base(row.Name), ".")), "."))
		}
		if row.Media != "" {
			file.Media = &row.Media
		}
		result[ref] = file
	}
	return result, nil
}

func (s *Store) SaveDeploymentTool(ctx context.Context, file domain.Upload) error {
	n, err := sqlc.New(s.Pool).InsertGrantedToolFile(ctx, sqlc.InsertGrantedToolFileParams{
		Tenant: file.Tenant, Actor: file.Actor, ActorRole: "end-user", FileID: file.ID, ObjectKey: file.Key,
		Filename: file.Name, Media: file.Media, Size: int32(file.Size),
	})
	if err == nil && n != 1 {
		return domain.ErrGrantFile
	}
	return err
}
