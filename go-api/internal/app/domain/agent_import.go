package domain

import (
	"encoding/json"
	"maps"
	"strconv"
	"unicode/utf8"
)

// ParseAgentDocument reads the same standalone shape from a YAML upload or
// the application member of an Agent package. The caller checks version and
// plugin availability before creating any resources.
func ParseAgentDocument(data map[string]any) (AgentDocument, error) {
	var doc AgentDocument
	ref := obj(data["agent"])
	id := text(ref["package_ref"])
	packages := obj(data["agent_packages"])
	if !onlyKeys(data, "version", "kind", "app", "site", "agent", "agent_packages", "dependencies") || !onlyKeys(ref, "package_ref") || len(packages) != 1 || id == "" {
		return doc, ErrInvalid
	}
	pkg, err := ParseAgentPackage(obj(packages[id]))
	if err != nil {
		return doc, err
	}
	doc = AgentDocument{Version: text(data["version"]), Kind: text(data["kind"]), App: obj(data["app"]), Agent: AgentPackageReference{PackageRef: id}, Packages: map[string]AgentPackage{id: pkg}, Dependencies: []map[string]any{}}
	if _, err = doc.Package(); err != nil {
		return AgentDocument{}, err
	}
	if data["site"] != nil {
		doc.Site = maps.Clone(obj(data["site"]))
		if doc.Site == nil {
			return AgentDocument{}, ErrInvalid
		}
		for key, value := range doc.Site {
			if _, ok := siteFields[key]; !ok {
				return AgentDocument{}, ErrInvalid
			}
			if value == nil {
				delete(doc.Site, key)
			}
		}
		if err = (&Document{Site: doc.Site}).validateSite(); err != nil {
			return AgentDocument{}, err
		}
	}
	if raw, ok := data["dependencies"]; ok {
		deps, valid := raw.([]any)
		if !valid {
			return AgentDocument{}, ErrInvalid
		}
		for _, d := range deps {
			if obj(d) == nil {
				return AgentDocument{}, ErrInvalid
			}
			doc.Dependencies = append(doc.Dependencies, obj(d))
		}
	}
	if err = ValidateDependencies(doc.Dependencies); err != nil {
		return AgentDocument{}, err
	}
	return doc, nil
}

// ParseAgentPackage also handles Agent packages embedded in workflows.
// Reapply the portable credential policy to untrusted imports even if they
// claim to have been exported from an already sanitized source.
func ParseAgentPackage(data map[string]any) (AgentPackage, error) {
	var p AgentPackage
	if !onlyKeys(data, "schema_version", "metadata", "soul", "omitted_assets", "workspace_skills") || obj(data["soul"]) == nil {
		return p, ErrInvalid
	}
	if version, exists := data["schema_version"]; exists {
		// Pydantic's Literal[1] also accepts true and 1.0, but not "1".
		switch version {
		case 1, true, json.Number("1"), json.Number("1.0"), float64(1):
		default:
			return p, ErrInvalid
		}
	}
	meta := obj(data["metadata"])
	if !onlyKeys(meta, "name", "description", "role", "icon_type", "icon", "icon_background") || text(meta["name"]) == "" || utf8.RuneCountInString(text(meta["name"])) > 255 {
		return p, ErrInvalid
	}
	for key, value := range meta {
		if value == nil && (key == "icon_type" || key == "icon" || key == "icon_background") {
			continue
		}
		if _, ok := value.(string); !ok {
			return p, ErrInvalid
		}
	}
	raw, err := json.Marshal(data["soul"])
	if err != nil {
		return p, ErrInvalid
	}
	soul, err := PortableAgentSoul(string(raw))
	if err != nil {
		return p, err
	}
	p = AgentPackage{Schema: 1, Metadata: meta, Soul: soul, Omitted: []map[string]any{}, WorkspaceSkills: []PackageSkill{}}
	for _, key := range []string{"omitted_assets", "workspace_skills"} {
		value, exists := data[key]
		if !exists {
			continue
		}
		list, ok := value.([]any)
		if !ok {
			return AgentPackage{}, ErrInvalid
		}
		for _, raw := range list {
			item := obj(raw)
			name, ok := item["name"].(string)
			if !ok {
				return AgentPackage{}, ErrInvalid
			}
			if key == "omitted_assets" {
				if !onlyKeys(item, "kind", "name", "hash", "mime_type", "size") || item["kind"] != "skill" && item["kind"] != "file" {
					return AgentPackage{}, ErrInvalid
				}
				for _, k := range []string{"hash", "mime_type"} {
					if _, ok := item[k].(string); !ok && item[k] != nil {
						return AgentPackage{}, ErrInvalid
					}
				}
				if item["size"] != nil && packageInteger(item["size"]) < 0 {
					return AgentPackage{}, ErrInvalid
				}
				p.Omitted = append(p.Omitted, item)
				continue
			}
			priority := packageInteger(item["priority"])
			if !onlyKeys(item, "name", "display_name", "description", "priority") || name == "" || utf8.RuneCountInString(name) > 64 || priority < 0 {
				return AgentPackage{}, ErrInvalid
			}
			for _, k := range []string{"display_name", "description"} {
				if v, exists := item[k]; exists {
					if _, ok := v.(string); !ok {
						return AgentPackage{}, ErrInvalid
					}
				}
			}
			p.WorkspaceSkills = append(p.WorkspaceSkills, PackageSkill{Name: name, DisplayName: text(item["display_name"]), Description: text(item["description"]), Priority: priority})
		}
	}
	return p, nil
}

func packageInteger(v any) int {
	var s string
	switch n := v.(type) {
	case json.Number:
		s = string(n)
	case string:
		s = n
	case int:
		return n
	default:
		return -1
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}
