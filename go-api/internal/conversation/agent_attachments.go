package conversation

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) AttachConfigFiles(ctx context.Context, t domain.AgentConfigTarget, ids []string) ([]map[string]any, error) {
	if len(ids) == 0 {
		return nil, domain.ErrInvalid
	}
	// Resolve names and metadata under the upload locks. Preserve the first
	// position of each name but use the last assignment in the batch.
	edit := domain.AgentConfigEdit{Files: make([]run.AgentAsset, len(ids))}
	for i, raw := range ids {
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, domain.ErrConsoleUpload
		}
		edit.Files[i] = run.AgentAsset{Kind: "upload_file", ID: id.String()}
	}
	if _, err := s.Store.EditConsoleAssets(ctx, t, &edit); err != nil {
		return nil, err
	}
	positions := map[string]int{}
	items := make([]map[string]any, 0, len(ids))
	for _, a := range edit.Files {
		item := domain.AssetItem(a, false)
		if i, ok := positions[a.Name]; ok {
			items[i] = item
		} else {
			positions[a.Name] = len(items)
			items = append(items, item)
		}
	}
	return items, nil
}

func (s *Service) AttachConfigSkill(ctx context.Context, t domain.AgentConfigTarget, filename string, data []byte) (map[string]any, error) {
	if t.Kind == "snapshot" {
		return nil, domain.ErrAssetReadOnly
	}
	staged, err := s.StageConfigSkill(ctx, t, filename, "", data)
	if err != nil {
		return nil, err
	}
	edit := domain.AgentConfigEdit{Skills: []skill.StagedArchive{staged}}
	c, err := s.Store.EditConsoleAssets(ctx, t, &edit)
	if err != nil {
		s.ConfigSkills.DiscardAgentArchives(ctx, t.Tenant, edit.Skills)
		return nil, err
	}
	asset, err := c.Asset("skill", staged.Name)
	if err != nil {
		return nil, err
	}
	return domain.AssetItem(asset, true), nil
}

func (s *Service) RemoveConfigAsset(ctx context.Context, t domain.AgentConfigTarget, name string, isSkill bool) error {
	name = strings.TrimSpace(name)
	if !run.ValidAssetName(name, isSkill) {
		return domain.ErrInvalid
	}
	var edit domain.AgentConfigEdit
	if isSkill {
		edit.Skills = []skill.StagedArchive{{Name: name}}
	} else {
		edit.Files = []run.AgentAsset{{Name: name}}
	}
	_, err := s.Store.EditConsoleAssets(ctx, t, &edit)
	return err
}
