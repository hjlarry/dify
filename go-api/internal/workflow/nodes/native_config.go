package nodes

import (
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func NativeConfig(s domain.AgentSoul, agent, snapshot string) (engine.Fields, []any) {
	config := engine.Fields{"shell": "shell", "agent_id": agent, "config_version": engine.Fields{"id": snapshot, "kind": "snapshot", "writable": false}, "env_keys": s.ConfigKeys(), "note": s.Note}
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
	for _, m := range nativeMention.FindAllString(s.Prompt.System, -1) {
		parts := strings.SplitN(strings.Trim(m, "[]\u00a7"), ":", 3)
		if len(parts) < 2 || parts[0] != "file" && parts[0] != "skill" || seen[parts[1]] {
			continue
		}
		name := parts[1]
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

func NativeMentions(s domain.AgentSoul) func(string, string) string {
	return func(kind, id string) string {
		switch kind {
		case "knowledge":
			for _, items := range [][]engine.Fields{s.Knowledge.Spaces, s.Knowledge.Sets} {
				for _, item := range items {
					if item["id"] == id {
						return firstName(item, "name", "id")
					}
				}
			}
		case "cli_tool":
			for _, tool := range s.Tools.CLI {
				if tool["id"] == id || tool["name"] == id {
					return firstName(tool, "name", "id")
				}
			}
		case "tool":
			for _, tool := range s.Tools.Dify {
				name := firstName(tool, "tool_name")
				if name != "" && name == id {
					return firstName(tool, "name", "tool_name")
				}
				prefixes := []string{firstName(tool, "provider"), firstName(tool, "provider_id"), firstName(tool, "plugin_id")}
				if prefixes[2] != "" && prefixes[0] != "" {
					prefixes = append(prefixes, prefixes[2]+"/"+prefixes[0])
				}
				for _, p := range prefixes {
					if p == "" {
						continue
					}
					op, found := strings.CutPrefix(id, p+"/")
					if !found || op == "" || strings.Contains(op, "/") {
						continue
					}
					if name != "" && op == name {
						return firstName(tool, "name", "tool_name")
					}
					if name == "" {
						if op == "*" {
							return "all " + firstName(tool, "provider", "provider_id", "plugin_id") + " tools"
						}
						return op
					}
				}
			}
		}
		return ""
	}
}
