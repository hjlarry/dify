package domain

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Existing IDs are always resolved in the destination workspace. A
// KnowledgeFS grant cannot be transferred through the package.
type AgentImportFacts struct{ ToolFiles, Uploads, Datasets map[string]bool }

func AgentImportNames(name string) []string {
	names := []string{name}
	runes := []rune(name)
	for i := 1; i < 100; i++ {
		suffix := " import"
		if i > 1 {
			suffix += " " + strconv.Itoa(i)
		}
		names = append(names, string(runes[:min(len(runes), 255-len(suffix))])+suffix)
	}
	return names
}

func agentWarning(code, path, message string, details View) View {
	return View{"code": "agent_" + code, "path": path, "message": message, "details": details}
}

func WorkspaceSkillWarning(name string) View {
	return agentWarning("workspace_skill_unresolved", "agent.workspace_skills", "Workspace Skill "+pyjson.Repr(name)+" is unavailable in the target workspace.", View{"name": name})
}

func (p AgentPackage) References() AgentImportFacts {
	ids := AgentImportFacts{ToolFiles: map[string]bool{}, Uploads: map[string]bool{}, Datasets: map[string]bool{}}
	for _, field := range []string{"config_skills", "config_files"} {
		for _, raw := range entries(p.Soul[field]) {
			item := obj(raw)
			if item["is_missing"] == true {
				continue
			}
			id := text(item["file_id"])
			if item["file_kind"] == "upload_file" {
				ids.Uploads[id] = true
			} else {
				ids.ToolFiles[id] = true
			}
		}
	}
	for _, raw := range entries(obj(p.Soul["knowledge"])["sets"]) {
		for _, dataset := range entries(obj(raw)["datasets"]) {
			ids.Datasets[text(obj(dataset)["id"])] = true
		}
	}
	return ids
}

func (p AgentPackage) resolveFiles(path string, facts AgentImportFacts) []View {
	warnings := []View{}
	for _, asset := range p.Omitted {
		name, kind := text(asset["name"]), text(asset["kind"])
		warnings = append(warnings, agentWarning(kind+"_omitted", path+".omitted_assets", "Agent "+kind+" "+pyjson.Repr(name)+" was not included in the portable package.", View{"name": name, "kind": kind}))
	}
	for _, files := range []struct {
		kind string
		ids  map[string]bool
	}{{"tool_file", facts.ToolFiles}, {"upload_file", facts.Uploads}} {
		for _, kind := range []string{"skill", "file"} {
			field := "config_" + kind + "s"
			for i, raw := range entries(p.Soul[field]) {
				file := obj(raw)
				if file["is_missing"] == true || file["file_kind"] != files.kind || files.ids[text(file["file_id"])] {
					continue
				}
				file["file_id"], file["is_missing"] = "", true
				name := text(file["name"])
				warnings = append(warnings, agentWarning(kind+"_missing", fmt.Sprintf("%s.soul.%s.%d", path, field, i), "Agent "+kind+" "+pyjson.Repr(name)+" is unavailable in the target workspace.", View{"name": name, "kind": kind}))
			}
		}
	}
	return warnings
}

// Resolve consumes a detached Soul. Warning order follows the editor fields.
func (p AgentPackage) Resolve(path string, facts AgentImportFacts) (string, []View, error) {
	warnings := p.resolveFiles(path, facts)
	add := func(code, field, message string, details View) {
		warnings = append(warnings, agentWarning(code, path+".soul."+field, message, details))
	}
	tools := obj(p.Soul["tools"])
	for i, raw := range entries(tools["dify_tools"]) {
		tool := obj(raw)
		provider := tool["provider"]
		if text(provider) == "" {
			provider = tool["provider_id"]
		}
		name := cmp.Or(text(tool["tool_name"]), text(provider))
		add("tool_authorization_required", fmt.Sprintf("tools.dify_tools.%d", i), "Agent tool "+pyjson.Repr(name)+" requires authorization.", View{"provider": provider, "tool_name": tool["tool_name"]})
	}
	secrets := func(env any) {
		for _, raw := range entries(obj(env)["secret_refs"]) {
			ref := obj(raw)
			name := cmp.Or(text(ref["name"]), text(ref["env_name"]), text(ref["key"]))
			add("secret_required", "env.secret_refs", "Agent secret "+pyjson.Repr(name)+" must be configured.", View{"name": name})
		}
	}
	secrets(p.Soul["env"])
	for _, cli := range entries(tools["cli_tools"]) {
		secrets(obj(cli)["env"])
	}
	for i, raw := range entries(obj(p.Soul["human"])["contacts"]) {
		contact := obj(raw)
		name := cmp.Or(text(contact["name"]), text(contact["email"]), "contact")
		add("human_contact_unresolved", fmt.Sprintf("human.contacts.%d", i), "Human contact "+pyjson.Repr(name)+" must be reselected.", View{"name": contact["name"], "email": contact["email"]})
	}
	knowledge := obj(p.Soul["knowledge"])
	for i, raw := range entries(knowledge["sets"]) {
		for j, dataset := range entries(obj(raw)["datasets"]) {
			d := obj(dataset)
			id := text(d["id"])
			if facts.Datasets[id] {
				continue
			}
			name := cmp.Or(text(d["name"]), "Knowledge")
			hash := sha256.Sum256([]byte(id + ":" + name))
			d["id"] = fmt.Sprintf("missing-dataset-%x", hash[:8])
			add("knowledge_unresolved", fmt.Sprintf("knowledge.sets.%d.datasets.%d", i, j), "Knowledge Base "+pyjson.Repr(name)+" is unavailable in the target workspace.", View{"name": name})
		}
	}
	for i, raw := range entries(knowledge["spaces"]) {
		space := obj(raw)
		space["is_missing"] = true
		name := text(space["name"])
		add("knowledge_fs_rebind_required", fmt.Sprintf("knowledge.spaces.%d", i), "Agent Knowledge Base "+pyjson.Repr(name)+" must be reselected in the target workspace.", View{"name": name})
	}
	if err := rejectSecret(p.Soul, "agent_soul"); err != nil {
		return "", nil, err
	}
	data, err := json.Marshal(p.Soul)
	if err != nil {
		return "", nil, ErrInvalid
	}
	config, err := run.DecodeAgentConfig(string(data))
	if err != nil {
		return "", nil, ErrInvalid
	}
	if err = config.ValidateShell(); err != nil {
		return "", nil, ComposerError(err.Error())
	}
	return string(data), warnings, nil
}
