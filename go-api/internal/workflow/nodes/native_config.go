package nodes

import (
	"fmt"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func NativeConfig(s domain.AgentSoul, session domain.AgentSession) (engine.Fields, []any) {
	kind := session.Scope.VersionKind()
	config := engine.Fields{"shell": "shell", "agent_id": session.Agent, "config_version": engine.Fields{"id": session.SnapshotID, "kind": kind, "writable": kind == "build_draft"}, "env_keys": s.ConfigKeys(), "note": s.Note}
	available := map[string]string{}
	warnings := []any{}
	for _, kind := range []string{"file", "skill"} {
		items := []engine.Fields{}
		assets := s.Files
		if kind == "skill" {
			assets = s.Skills
		}
		for _, asset := range assets {
			if asset.Missing {
				warnings = append(warnings, engine.Fields{"section": "agent_soul.config", "code": "config_asset_missing", "message": fmt.Sprintf("config %s '%s' is unavailable and was excluded from runtime.", kind, asset.Name)})
				continue
			}
			available[asset.Name] = kind
			items = append(items, asset.Metadata(kind == "skill"))
		}
		config[kind+"s"] = items
	}
	mentions := map[string][]string{"file": {}, "skill": {}}
	seen := map[string]bool{}
	parsed, _ := domain.PromptMentions(s.Prompt.System)
	for _, m := range parsed {
		if m.Kind != "file" && m.Kind != "skill" || seen[m.ID] {
			continue
		}
		name := m.ID
		seen[name] = true
		if kind := available[name]; kind != "" {
			mentions[kind] = append(mentions[kind], name)
		} else {
			warnings = append(warnings, engine.Fields{"section": "agent_soul.prompt.system_prompt", "code": "mention_target_missing", "message": fmt.Sprintf("config mention '%s' has no matching config asset.", name)})
		}
	}
	for kind, list := range mentions {
		config["mentioned_"+kind+"_names"] = list
	}
	return config, warnings
}
