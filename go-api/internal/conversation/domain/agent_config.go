package domain

import (
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type AgentConfigTarget struct {
	Tenant  string `json:"tenant_id"`
	Agent   string `json:"-"`
	User    string `json:"user_id"`
	Version string `json:"config_version_id"`
	Kind    string `json:"config_version_kind"`
}

func (t AgentConfigTarget) Validate() error {
	if uuid.Validate(t.Tenant) != nil || uuid.Validate(t.Agent) != nil || uuid.Validate(t.Version) != nil {
		return ErrInvalid
	}
	switch t.Kind {
	case "snapshot", "draft":
	case "build_draft":
		if t.User == "" {
			return identity.Reject(400, "missing_user_id", "user_id is required for build draft config access")
		}
		if uuid.Validate(t.User) != nil {
			return ErrConfigVersion
		}
	default:
		return ErrInvalid
	}
	return nil
}

var ErrConfigVersion = identity.Reject(404, "config_version_not_found", "agent config version was not found")
var ErrConfigAgent = identity.Reject(404, "agent_not_found", "agent does not belong to this tenant")

func (t AgentConfigTarget) DraftOwner() string {
	if t.Kind == "build_draft" {
		return t.User
	}
	return ""
}

type AgentConfig struct {
	AgentConfigTarget
	Soul run.AgentSoul
}

func (t AgentConfigTarget) SkillSelection() run.SkillSelection {
	return run.SkillSelection{Tenant: t.Tenant, Agent: t.Agent, Snapshot: t.Version, Draft: t.Kind != "snapshot"}
}
func (t AgentConfigTarget) VersionInfo() map[string]any {
	return map[string]any{"id": t.Version, "kind": t.Kind, "writable": t.Kind == "draft" || t.Kind == "build_draft"}
}
func (a AgentConfig) Manifest() map[string]any {
	cfg := map[string]any{"agent_id": a.Agent, "config_version": a.VersionInfo(), "env_keys": a.Soul.ConfigKeys(), "note": a.Soul.Note}
	for kind, assets := range map[string][]run.AgentAsset{"skills": a.Soul.Skills, "files": a.Soul.Files} {
		items := make([]map[string]any, 0, len(assets))
		for _, asset := range assets {
			items = append(items, AssetItem(asset, kind == "skills"))
		}
		cfg[kind] = map[string]any{"items": items}
	}
	return cfg
}

func AssetItem(asset run.AgentAsset, skill bool) map[string]any {
	m := asset.Metadata(skill)
	m["id"], m["file_id"], m["is_missing"], m["hash"] = asset.Name, asset.ID, asset.Missing, asset.Hash
	if skill && asset.WorkspaceSkillID != "" {
		m["id"] = asset.WorkspaceSkillID
		delete(m, "is_missing")
	}
	return m
}

func (a AgentConfig) Asset(kind, name string) (run.AgentAsset, error) {
	name = strings.TrimSpace(name)
	if kind != "file" && kind != "skill" || !run.ValidAssetName(name, kind == "skill") {
		return run.AgentAsset{}, ErrInvalid
	}
	assets := a.Soul.Files
	if kind == "skill" {
		assets = a.Soul.Skills
	}
	for _, asset := range assets {
		if asset.Name == name {
			if asset.Missing {
				return run.AgentAsset{}, identity.Reject(409, "config_"+kind+"_missing", "Config "+kind+" must be uploaded before it can be used.")
			}
			return asset, nil
		}
	}
	return run.AgentAsset{}, MissingAsset(kind)
}
func MissingAsset(kind string) error {
	return identity.Reject(404, "config_"+kind+"_not_found", "Config "+kind+" not found.")
}
