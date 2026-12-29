package conversation

import (
	"cmp"
	"context"
	"time"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) ConfigDownload(ctx context.Context, c domain.AgentConfig, kind, name string) (object, error) {
	asset, err := c.Asset(kind, name)
	if err != nil {
		return nil, err
	}
	return s.assetDownload(ctx, c.Tenant, kind, asset)
}
func (s *Service) assetUpload(ctx context.Context, tenant, kind string, asset run.AgentAsset) (knowledge.Upload, error) {
	store := s.Workflows.Knowledge.Files.Store
	var u knowledge.Upload
	var err error
	switch asset.Kind {
	case "tool_file":
		u, err = store.ToolFile(ctx, tenant, asset.ID)
	case "upload_file":
		u, err = store.Upload(ctx, tenant, asset.ID)
	default:
		return u, domain.ErrInvalid
	}
	if err != nil || u.Tenant != tenant || u.AgentRun != "" {
		return knowledge.Upload{}, domain.MissingAsset(kind)
	}
	return u, nil
}

func (s *Service) assetDownload(ctx context.Context, tenant, kind string, asset run.AgentAsset) (object, error) {
	u, err := s.assetUpload(ctx, tenant, kind, asset)
	if err != nil {
		return nil, err
	}
	name, media := asset.Name, "application/octet-stream"
	if kind == "skill" {
		name += ".zip"
		media = "application/zip"
	}
	preview := s.Workflows.Knowledge.Files.Preview
	var uri string
	if asset.Kind == "tool_file" {
		uri, err = preview.ToolURI(u.ID, pluginExtension(u.Name, u.Media), time.Now())
		uri += "&as_attachment=true"
	} else {
		uri, err = preview.URI("file", u.ID, true, time.Now())
	}
	if err != nil {
		return nil, domain.MissingAsset(kind)
	}
	return object{"filename": name, "download_uri": uri, "size": u.Size, "mime_type": cmp.Or(u.Media, media)}, nil
}

// TemporarySkill serves a single captured archive. The sandbox cannot
// select a configuration version, tenant or arbitrary storage record.
func (s *Service) TemporarySkill(ctx context.Context, id run.ChildIdentity, name string) (object, error) {
	owner, err := s.Workflows.OpenCallFile(ctx, run.FileAuthority{Call: id.ID, Token: id.Token, Native: id.Run}, true)
	if err != nil {
		return nil, err
	}
	child, err := s.Workflows.ChildAccess(ctx, owner.Parent.Tenant, owner.Parent.App, owner.Context, id)
	if err != nil || child.Plan == nil {
		return nil, domain.MissingAsset("skill")
	}
	for _, grant := range child.Plan.Skills {
		if grant.Name == name {
			return s.assetDownload(ctx, owner.Parent.Tenant, "skill", run.AgentAsset{Kind: "tool_file", ID: grant.ID, Name: name})
		}
	}
	return nil, domain.MissingAsset("skill")
}
