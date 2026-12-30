package domain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// PackagedTool describes a single, published workflow at the exact version
// invoked by the exporting workspace. The local provider ID is allocated
// separately during import.
type PackagedTool struct {
	ID          string              `json:"id"`
	Path        string              `json:"path"`
	Size        int64               `json:"size"`
	SHA         string              `json:"sha256"`
	ProviderID  string              `json:"provider_id"`
	Name        string              `json:"name"`
	Label       string              `json:"label"`
	Icon        map[string]string   `json:"icon"`
	Description string              `json:"description"`
	Parameters  []map[string]string `json:"parameters"`
	Labels      []string            `json:"labels"`
	Privacy     string              `json:"privacy_policy"`
}

type ToolPackageSource struct {
	App, Workflow, Maintainer                     string
	ProviderID, Name, Label, Description, Privacy string
	Icon, Parameters                              string
	Labels                                        []string
}

// Decode provider configuration only after checking the caller's access
// to the workflow. Inaccessible providers remain opaque references.
func (s ToolPackageSource) Definition() (PackagedTool, error) {
	var icon map[string]any
	var params []any
	if json.Unmarshal([]byte(s.Icon), &icon) != nil || json.Unmarshal([]byte(s.Parameters), &params) != nil {
		return PackagedTool{}, ErrInvalid
	}
	labels := make([]any, len(s.Labels))
	for i, v := range s.Labels {
		labels[i] = v
	}
	return ParseToolDefinition(map[string]any{"provider_id": s.ProviderID, "name": s.Name, "label": s.Label, "description": s.Description, "icon": icon, "parameters": params, "labels": labels, "privacy_policy": s.Privacy})
}

var (
	workflowToolName   = regexp.MustCompile("^[a-zA-Z0-9_]{1,255}$")
	workflowToolID     = regexp.MustCompile("^w_[0-9]{6}$")
	workflowToolDigest = regexp.MustCompile("^[0-9a-f]{64}$")
)

func (p *PackagedTool) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v map[string]any
	if dec.Decode(&v) != nil {
		return ErrInvalid
	}
	m, err := ParseToolDefinition(v)
	if err != nil {
		return err
	}
	m.ID, m.Path, m.SHA = text(v["id"]), text(v["path"]), text(v["sha256"])
	m.Size = int64(toolMemberSize(v["size"]))
	if !workflowToolID.MatchString(m.ID) || m.Path != m.ID+".ifpkg" || m.Size < 0 || !workflowToolDigest.MatchString(m.SHA) {
		return ErrInvalid
	}
	*p = m
	return nil
}

// The 1.21.1 manifest accepts integer-valued decimals and booleans.
func toolMemberSize(v any) int {
	switch n := v.(type) {
	case bool:
		if n {
			return 1
		}
		return 0
	case json.Number:
		v = n.String()
	}
	s := strings.TrimSpace(text(v))
	if i, frac, found := strings.Cut(s, "."); found && frac != "" && strings.Trim(frac, "0") == "" {
		s = i
	}
	return packageInteger(s)
}

func ParseToolDefinition(v map[string]any) (PackagedTool, error) {
	var p PackagedTool
	for _, k := range []string{"provider_id", "name", "label", "description", "privacy_policy"} {
		if _, ok := v[k].(string); !ok {
			return p, ErrInvalid
		}
	}
	p.ProviderID, p.Name, p.Label = text(v["provider_id"]), text(v["name"]), text(v["label"])
	p.Description, p.Privacy = text(v["description"]), text(v["privacy_policy"])
	if uuid.Validate(p.ProviderID) != nil || !workflowToolName.MatchString(p.Name) || utf8.RuneCountInString(p.Label) > 255 {
		return p, ErrInvalid
	}
	fields := func(raw any, keys ...string) map[string]string {
		m := map[string]string{}
		for _, k := range keys {
			val, ok := obj(raw)[k].(string)
			if !ok {
				return nil
			}
			m[k] = val
		}
		return m
	}
	p.Icon = fields(v["icon"], "background", "content")
	params, ok := v["parameters"].([]any)
	if p.Icon == nil || !ok {
		return p, ErrInvalid
	}
	p.Parameters = []map[string]string{}
	for _, raw := range params {
		item := fields(raw, "name", "description", "form")
		switch item["form"] {
		case "schema", "form", "llm":
			p.Parameters = append(p.Parameters, item)
		default:
			return p, ErrInvalid
		}
	}
	labels, ok := v["labels"].([]any)
	if !ok {
		return p, ErrInvalid
	}
	p.Labels = []string{}
	for _, raw := range labels {
		label, ok := raw.(string)
		if !ok {
			return p, ErrInvalid
		}
		p.Labels = append(p.Labels, label)
	}
	return p, nil
}
