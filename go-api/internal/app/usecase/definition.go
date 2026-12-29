package usecase

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	chat "github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) SharedParameters(ctx context.Context, sub identity.WebSubject, limits files.UploadLimits) (domain.View, error) {
	d, err := s.Apps.SharedDefinition(ctx, sub.WebApp)
	if err != nil {
		return nil, err
	}
	fields, err := d.FeatureFields()
	if err != nil {
		return nil, identity.ErrAppBroken
	}
	if d.Agent != "" {
		var soul run.AgentSoul
		if json.Unmarshal([]byte(d.Agent), &soul) != nil || chat.ApplyAgentPresentation(soul, fields) != nil {
			return nil, identity.ErrAppBroken
		}
	}
	out := domain.PublicParameters(fields)
	out["system_parameters"] = domain.View{
		"image_file_size_limit": limits.Image, "video_file_size_limit": limits.Video, "audio_file_size_limit": limits.Audio,
		"file_size_limit": limits.File, "workflow_file_upload_limit": limits.Workflow}
	cfg := s.Auth.Config
	out["account_login_enabled"] = cfg.WebappAccountLogin
	out["allow_anonymous_end_user_auth"] = cfg.AnonymousEndUserAuth
	out["console_web_url"] = strings.TrimRight(cfg.ConsoleWebURL, "/")
	out["connection_revision"] = nil
	out["connection_requirements"] = []any{}
	out["requires_end_user_connections"] = false
	if d.Graph != nil {
		for _, n := range d.Graph.Nodes {
			if n.Type != "custom-note" && n.Data["type"] == "tool" && n.Data["credential_source"] == "end_user" {
				// Never authorize a personal tool under an empty connection contract.
				return nil, identity.ErrAppBroken
			}
		}
		snapshot, err := json.Marshal(domain.View{"tenant_id": sub.Tenant, "app_id": sub.App, "providers": []any{}, "requirements": []any{}})
		if err != nil {
			return nil, err
		}
		rev, err := s.Apps.ConnectionRevision(ctx, sub.Tenant, sub.App, string(snapshot))
		if err != nil {
			return nil, err
		}
		out["connection_revision"] = rev
	}
	return out, nil
}

func (s *Service) SharedMeta(ctx context.Context, sub identity.WebSubject) (domain.View, error) {
	d, err := s.Apps.SharedDefinition(ctx, sub.WebApp)
	if err != nil {
		return nil, err
	}
	tools, err := d.ToolSources()
	if err != nil {
		return nil, identity.ErrAppBroken
	}
	var ids []string
	for i, tool := range tools {
		if tool.Kind != "api" {
			continue
		}
		if id, err := uuid.Parse(tool.Provider); err == nil {
			tools[i].Provider = id.String()
			ids = append(ids, id.String())
		}
	}
	stored, err := s.Apps.ToolIcons(ctx, sub.Tenant, ids)
	if err != nil {
		return nil, err
	}
	icons := domain.View{}
	base := strings.TrimRight(s.Auth.Config.ConsoleAPIURL, "/") + "/console/api/workspaces/current/tool-provider/builtin/"
	for _, t := range tools {
		switch t.Kind {
		case "builtin":
			icons[t.Name] = base + t.Provider + "/icon"
		case "api":
			icon, ok := stored[t.Provider]
			if !ok {
				icon = domain.View{"background": "#252525", "content": "😁"}
			}
			icons[t.Name] = icon
		}
	}
	return domain.View{"tool_icons": icons}, nil
}
