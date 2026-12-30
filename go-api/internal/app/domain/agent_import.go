package domain

import (
	"cmp"
	"encoding/json"

	"maps"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"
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

type AgentImport struct {
	App         Metadata
	Agent       AgentMetadata
	Package     AgentPackage
	Site        map[string]any
	Archive     bool
	Files       []PackageFile
	RequireIcon bool
}

// A standalone YAML App takes its visual identity from the App header.
// A roster archive can carry independent App, Agent and Site icons.
func (d AgentDocument) PrepareImport(o ImportOptions, archive bool) (AgentImport, error) {
	var in AgentImport
	if o.Target != "" {
		return in, Invalid("Agent Apps do not support overwriting an existing App.")
	}
	if o.ListMode != "" && o.ListMode != "agent" {
		return in, Invalid("App mode does not match this app list.")
	}
	p, err := d.Package()
	if err != nil {
		return in, err
	}
	readMeta := func(value map[string]any) (Metadata, error) {
		raw, err := json.Marshal(value)
		var m Metadata
		if err != nil || json.Unmarshal(raw, &m) != nil {
			return m, ErrInvalid
		}
		m.Mode, m.MaxActive = "agent", nil
		return m, nil
	}
	app, err := readMeta(d.App)
	if err != nil {
		return in, err
	}
	meta, err := readMeta(p.Metadata)
	if err != nil {
		return in, err
	}
	if archive {
		app.Name, app.Description, app.AnswerIcon = meta.Name, meta.Description, false
	} else {
		app.Name = cmp.Or(app.Name, meta.Name)
		app.Description = cmp.Or(app.Description, meta.Description)
	}
	app.Name = cmp.Or(o.Name, app.Name)
	app.Description = cmp.Or(o.Description, app.Description)
	for _, m := range []*Metadata{&app, &meta} {
		if o.IconType != nil {
			m.IconType = o.IconType
		}
		if o.Icon != nil {
			m.Icon = o.Icon
		}
		if o.Background != nil {
			m.IconBackground = o.Background
		}
		if m.IconType != nil && *m.IconType == "image" && (m.Icon == nil || uuid.Validate(*m.Icon) != nil) {
			if archive && o.Icon != nil {
				return in, ErrIcon
			}
			m.FallbackIcon()
		}
	}
	if app.IconType == nil || *app.IconType != "emoji" && *app.IconType != "image" && *app.IconType != "link" {
		app.FallbackIcon()
	}
	if archive && (app.Icon == nil || *app.Icon == "") {
		app.FallbackIcon()
	}
	if app.IconBackground == nil {
		bg := "#FFFFFF"
		if archive {
			bg = "#FFEAD5"
		}
		app.IconBackground = &bg
	}
	meta.Name, meta.Description = app.Name, app.Description
	if !archive || meta.IconType == nil {
		meta = app
	}
	role := text(p.Metadata["role"])
	agent := AgentMetadata{Metadata: meta, Role: &role}
	if err = app.Validate(false); err != nil {
		return in, err
	}
	if err = agent.Validate(); err != nil {
		return in, err
	}
	return AgentImport{App: app, Agent: agent, Package: p, Site: d.Site, Archive: archive, RequireIcon: archive && o.Icon != nil}, nil
}

// YAML imports use the App importer's version and confirmation policy.
// A standalone package reader additionally checks the exact document shape.
func (d *Document) PrepareAgent(o ImportOptions) (AgentImport, error) {
	if d.Agent == nil || d.Agents == nil {
		return AgentImport{}, Invalid("Missing Agent package data")
	}
	ref := text(d.Agent["package_ref"])
	if ref == "" || d.Agents[ref] == nil {
		return AgentImport{}, Invalid("Agent package_ref is missing or invalid")
	}
	pkg, err := ParseAgentPackage(obj(d.Agents[ref]))
	if err != nil {
		return AgentImport{}, err
	}
	if err = d.validateSite(); err != nil {
		return AgentImport{}, err
	}
	doc := AgentDocument{Version: DSLVersion, Kind: "app", App: d.App.appHeader(), Site: d.Site, Agent: AgentPackageReference{PackageRef: ref}, Packages: map[string]AgentPackage{ref: pkg}}
	return doc.PrepareImport(o, false)
}
