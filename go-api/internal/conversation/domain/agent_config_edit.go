package domain

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type AgentConfigEdit struct {
	Files   []run.AgentAsset      `json:"-"`
	Skills  []skill.StagedArchive `json:"-"`
	EnvText *string               `json:"env_text"`
	Prompt  *string               `json:"prompt"`
	Note    *string               `json:"note"`
}

var agentReference = regexp.MustCompile(`\[\x{a7}agent:[^\x{a7}]*\x{a7}\]`)

func AgentReferences(text string) []string {
	refs := agentReference.FindAllString(text, -1)
	return slices.DeleteFunc(refs, func(ref string) bool {
		label, ok := strings.CutSuffix(strings.TrimPrefix(ref, "[\u00a7agent:"), ":output\u00a7]")
		return ok && !strings.Contains(label, ":") && utf8.RuneCountInString(label) <= 255 && uuid.Validate(label) != nil
	})
}

func (e AgentConfigEdit) Apply(raw string) (string, run.AgentSoul, error) {
	soul, err := run.DecodeAgentConfig(raw)
	if err != nil {
		return "", soul, err
	}
	// Keep fields the execution projection does not use, including disabled tools,
	// model provider metadata and integer IDs outside the float64 range.
	var config map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&config) != nil || config == nil {
		return "", soul, ErrInvalid
	}
	if e.Prompt != nil {
		if !slices.Equal(AgentReferences(*e.Prompt), AgentReferences(soul.Prompt.System)) {
			return "", soul, identity.Reject(400, "builder_delegation_read_only", "Builder cannot edit Call agent references.")
		}
		prompt, _ := config["prompt"].(map[string]any)
		if prompt == nil {
			prompt = map[string]any{}
			config["prompt"] = prompt
		}
		prompt["system_prompt"] = *e.Prompt
	}
	if e.Note != nil {
		config["config_note"] = *e.Note
	}
	if e.EnvText != nil {
		vars, err := applyEnv(soul.Env.Variables, *e.EnvText)
		if err != nil {
			return "", soul, err
		}
		env, _ := config["env"].(map[string]any)
		if env == nil {
			env = map[string]any{}
			config["env"] = env
		}
		env["variables"] = vars
	}
	if len(e.Files) > 0 {
		config["config_files"] = mergeConfigAssets(soul.Files, e.Files, false)
	}
	if len(e.Skills) > 0 {
		updates := make([]run.AgentAsset, len(e.Skills))
		for i, item := range e.Skills {
			size, media := int64(item.Size), "application/zip"
			updates[i] = run.AgentAsset{Name: item.Name, ID: item.ID, Description: item.Description, Hash: &item.Hash, Size: &size, Media: &media, Kind: "tool_file"}
		}
		config["config_skills"] = mergeConfigAssets(soul.Skills, updates, true)
	}
	b, err := json.Marshal(config)
	if err != nil {
		return "", soul, err
	}
	soul, err = run.DecodeAgentConfig(string(b))
	return string(b), soul, err
}

// Preserve the position of existing names (including missing placeholders)
// and apply all updates in declaration order. A nil file_ref deletes an item.
func mergeConfigAssets(current, updates []run.AgentAsset, skill bool) []map[string]any {
	order := make([]string, 0, len(current))
	assets := make(map[string]run.AgentAsset, len(current))
	for _, a := range current {
		order = append(order, a.Name)
		assets[a.Name] = a
	}
	for _, a := range updates {
		if _, found := assets[a.Name]; !found && a.ID != "" {
			order = append(order, a.Name)
		}
		if _, found := assets[a.Name]; found || a.ID != "" {
			assets[a.Name] = a
		}
	}
	out := make([]map[string]any, 0, len(order))
	for _, name := range order {
		a := assets[name]
		if a.ID == "" && !a.Missing {
			continue
		}
		m := a.Metadata(skill)
		m["file_id"], m["file_kind"], m["hash"], m["is_missing"] = a.ID, a.Kind, a.Hash, a.Missing
		out = append(out, m)
	}
	return out
}

type ConfigRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
type ConfigUpdate struct {
	Name string     `json:"name"`
	Ref  *ConfigRef `json:"file_ref"`
}
type ConfigPush struct {
	Files   []ConfigUpdate `json:"files"`
	Skills  []ConfigUpdate `json:"skills"`
	EnvText *string        `json:"env_text"`
	Note    *string        `json:"note"`
}

func (u ConfigUpdate) Asset(skill bool) (run.AgentAsset, error) {
	a := run.AgentAsset{Name: strings.TrimSpace(u.Name)}
	if !run.ValidAssetName(a.Name, skill) {
		return a, ErrInvalid
	}
	if u.Ref == nil {
		return a, nil
	}
	if u.Ref.Kind != "upload_file" && u.Ref.Kind != "tool_file" {
		return a, ErrInvalid
	}
	if skill && u.Ref.Kind != "tool_file" {
		return a, identity.Reject(400, "invalid_skill_file_ref", "config skills must be uploaded as tool files")
	}
	id, err := uuid.Parse(u.Ref.ID)
	if err != nil {
		return a, MissingConfigSource(u.Ref.Kind)
	}
	a.ID, a.Kind = id.String(), u.Ref.Kind
	return a, nil
}
func MissingConfigSource(kind string) error {
	if kind == "tool_file" {
		return identity.Reject(404, "source_not_found", "source ToolFile not found for this tenant")
	}
	return identity.Reject(404, "source_not_found", "source UploadFile not found for this tenant")
}

var ErrConfigReadOnly = identity.Reject(403, "config_not_writable", "config push is only allowed for build drafts")
