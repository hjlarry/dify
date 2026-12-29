package repo

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Serialize read-modify-write on Agent then draft, in the same order as
// checkout and publish. The runtime may only mutate its own Build draft.
func (s Store) EditAgentConfig(ctx context.Context, t domain.AgentConfigTarget, edit domain.AgentConfigEdit) (domain.AgentConfig, error) {
	a := domain.AgentConfig{AgentConfigTarget: t}
	if err := t.Validate(); err != nil {
		return a, err
	}
	if t.Kind != "build_draft" {
		if _, err := s.AgentConfig(ctx, t); err != nil {
			return a, err
		}
		return a, domain.ErrConfigReadOnly
	}
	return s.editConfig(ctx, t, edit, false)
}

// Console edits resolve the requested file names and metadata in place
// while holding upload locks. The Inner API cannot opt in to draft writes.
func (s Store) EditConsoleAssets(ctx context.Context, t domain.AgentConfigTarget, edit *domain.AgentConfigEdit) (domain.AgentConfig, error) {
	if err := t.Validate(); err != nil {
		return domain.AgentConfig{}, err
	}
	if t.Kind == "snapshot" {
		if _, err := s.AgentConfig(ctx, t); err != nil {
			return domain.AgentConfig{}, err
		}
		return domain.AgentConfig{}, domain.ErrAssetReadOnly
	}
	if edit.Prompt != nil || edit.EnvText != nil || edit.Note != nil {
		return domain.AgentConfig{}, domain.ErrInvalid
	}
	return s.editConfig(ctx, t, *edit, true)
}

func (s Store) editConfig(ctx context.Context, t domain.AgentConfigTarget, edit domain.AgentConfigEdit, console bool) (domain.AgentConfig, error) {
	a := domain.AgentConfig{AgentConfigTarget: t}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockEditableAgent(ctx, sqlc.LockEditableAgentParams{Tenant: t.Tenant, Agent: t.Agent}); err != nil {
			return noRow(err, domain.ErrConfigAgent)
		}
		raw, err := q.LockAgentDraft(ctx, sqlc.LockAgentDraftParams{Tenant: t.Tenant, Agent: t.Agent, Version: t.Version, Kind: t.Kind, OwnerID: t.DraftOwner()})
		if err != nil {
			return noRow(err, domain.ErrConfigVersion)
		}
		if err = lockConfigAssets(ctx, q, t, edit, console); err != nil {
			return err
		}
		updated, soul, err := edit.Apply(raw)
		if err != nil {
			return err
		}
		a.Soul = soul
		if raw == updated {
			return nil
		}
		n, err := q.SaveEditedAgentDraft(ctx, sqlc.SaveEditedAgentDraftParams{Tenant: t.Tenant, Agent: t.Agent, Version: t.Version, Config: updated})
		if err == nil && n != 1 {
			return domain.ErrConfigVersion
		}
		if err == nil && t.Kind == "draft" {
			return q.ReviseManagedAgentDraft(ctx, sqlc.ReviseManagedAgentDraftParams{Tenant: t.Tenant, Scope: "agent:" + t.Agent, Previous: raw, Config: updated})
		}
		return err
	})
	return a, err
}

func lockConfigAssets(ctx context.Context, q *sqlc.Queries, t domain.AgentConfigTarget, edit domain.AgentConfigEdit, console bool) error {
	var uploads, tools []string
	for _, a := range edit.Files {
		if a.ID == "" {
			continue
		}
		if a.Kind == "upload_file" {
			uploads = append(uploads, a.ID)
		} else {
			tools = append(tools, a.ID)
		}
	}
	if len(uploads)+len(tools) > 0 {
		rows, err := q.LockConfigSources(ctx, sqlc.LockConfigSourcesParams{Tenant: t.Tenant, UploadIds: uploads, ToolIds: tools})
		if err != nil {
			return err
		}
		sources := make(map[domain.ConfigRef]sqlc.LockConfigSourcesRow, len(rows))
		for _, row := range rows {
			sources[domain.ConfigRef{ID: row.ID, Kind: row.Kind}] = row
		}
		for i, a := range edit.Files {
			if a.ID == "" {
				continue
			}
			row, ok := sources[domain.ConfigRef{ID: a.ID, Kind: a.Kind}]
			if console {
				if !ok || a.Kind != "upload_file" {
					return domain.ErrConsoleUpload
				}
				a.Name = strings.TrimSpace(row.Name)
				if !run.ValidAssetName(a.Name, false) {
					return domain.ErrInvalid
				}
			} else if !ok {
				return domain.MissingConfigSource(a.Kind)
			}
			size := int64(row.Size)
			a.Size, a.Media, a.Hash = &size, row.MimeType, row.Hash
			edit.Files[i] = a
		}
	}
	for _, f := range edit.Skills {
		if f.ID == "" || f.Key == "" {
			continue
		}
		if err := q.StoreSkillBlob(ctx, sqlc.StoreSkillBlobParams{Tenant: t.Tenant, Account: t.User, FileID: f.ID, Name: f.Name + ".zip", Mimetype: "application/zip", StorageKey: f.Key, Size: f.Size}); err != nil {
			return err
		}
	}
	return nil
}
