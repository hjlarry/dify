package conversation

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

type ConfigSkills interface {
	StageAgentArchive(context.Context, skill.Scope, string, string, []byte) (skill.StagedArchive, error)
	DiscardAgentArchives(context.Context, string, []skill.StagedArchive)
}

func (s *Service) stageConfigSkill(ctx context.Context, t domain.AgentConfigTarget, u domain.ConfigUpdate) (skill.StagedArchive, error) {
	a, err := u.Asset(true)
	if err != nil || a.ID == "" {
		return skill.StagedArchive{Name: a.Name}, err
	}
	file, err := s.assetUpload(ctx, t.Tenant, "skill", a)
	if err != nil {
		return skill.StagedArchive{}, domain.MissingConfigSource(a.Kind)
	}
	files := s.Workflows.Knowledge.Files
	if file.Size < 0 || file.Size > int64(files.Limits.Skill)<<20 {
		return skill.StagedArchive{}, identity.Reject(400, "archive_too_large", "skill archive exceeds size limit")
	}
	data, err := files.ToolBytes(ctx, file)
	if err != nil {
		return skill.StagedArchive{}, domain.MissingConfigSource(a.Kind)
	}
	return s.StageConfigSkill(ctx, t, file.Name, a.Name, data)
}

func (s *Service) StageConfigSkill(ctx context.Context, t domain.AgentConfigTarget, filename, name string, data []byte) (skill.StagedArchive, error) {
	if s.ConfigSkills == nil {
		return skill.StagedArchive{}, domain.ErrConfig
	}
	f, err := s.ConfigSkills.StageAgentArchive(ctx, skill.Scope{Tenant: t.Tenant, Account: t.User}, filename, name, data)
	var failure *skill.Failure
	if errors.As(err, &failure) {
		return f, identity.Reject(failure.Status, failure.Code, failure.Message)
	}
	return f, err
}

func (s *Service) PushAgentConfig(ctx context.Context, t domain.AgentConfigTarget, p domain.ConfigPush) (domain.AgentConfig, error) {
	var empty domain.AgentConfig
	edit := domain.AgentConfigEdit{Note: p.Note, EnvText: p.EnvText}
	if _, err := s.Store.AgentConfig(ctx, t); err != nil {
		return empty, err
	}
	if t.Kind != "build_draft" {
		return empty, domain.ErrConfigReadOnly
	}
	for _, u := range p.Files {
		a, err := u.Asset(false)
		if err != nil {
			return empty, err
		}
		edit.Files = append(edit.Files, a)
	}
	// Normalize outside the draft lock. Keep superseded entries for ordering,
	// but only insert a ToolFile for the final assignment to each name.
	var pending []skill.StagedArchive
	committed := false
	defer func() {
		if !committed {
			pending = append(pending, edit.Skills...)
		}
		if len(pending) > 0 && s.ConfigSkills != nil {
			s.ConfigSkills.DiscardAgentArchives(ctx, t.Tenant, pending)
		}
	}()
	last := map[string]int{}
	for _, u := range p.Skills {
		f, err := s.stageConfigSkill(ctx, t, u)
		if err != nil {
			return empty, err
		}
		if i, ok := last[f.Name]; ok && edit.Skills[i].ID != "" {
			pending = append(pending, edit.Skills[i])
			edit.Skills[i].Key = ""
		}
		last[f.Name] = len(edit.Skills)
		edit.Skills = append(edit.Skills, f)
	}
	c, err := s.Store.EditAgentConfig(ctx, t, edit)
	committed = err == nil
	return c, err
}
