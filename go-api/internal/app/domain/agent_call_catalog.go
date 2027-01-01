package domain

import (
	"slices"
	"strconv"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrCallCard    = identity.Reject(404, "not_found", "Call Agent target not found.")
	ErrCallCatalog = identity.Reject(503, "internal_server_error", "Unable to read Call Agent targets. Try again.")
)

type CallSource struct {
	Parent   string
	Composer AgentComposer
}

func (f Filter) SeesAgent(id string) bool {
	return id != "" && (f.Unrestricted || slices.Contains(f.Permitted, id))
}

func CallIdentity(kind, id string) View { return View{"kind": kind, "id": id} }

func CallKind(kind string) bool { return kind == "dify" || kind == "external" }

func (f Filter) SeesTarget(kind, id string) bool {
	return f.SeesAgent(id) && (kind == "dify" || kind == "external" && f.AllowExternalCalls)
}

// CallCard exposes only immutable declarations. No model parameters,
// variable defaults, asset locations or current workspace Skill labels.
func (c AgentComposer) CallCard(name, summary, id string, version int32, bindings []string) View {
	inputs, skills := []View{}, []View{}
	modes := []string{"text/plain"}
	for _, v := range c.Config.AppVariables {
		inputs = append(inputs, View{"name": v.Name, "label": v.Name, "required": v.Required, "type": v.Type})
		if len(modes) == 1 && (v.Type == "file" || v.Type == "files" || v.Type == "file-list") {
			modes = append(modes, "application/octet-stream")
		}
	}
	add := func(id, name, description string) {
		skills = append(skills, View{"id": id, "name": name, "description": description, "examples": []string{}, "input_modes": []string{}, "output_modes": []string{}})
	}
	for _, s := range c.Config.Skills {
		if !s.Missing {
			add("config:"+s.Name, s.Name, s.Description)
		}
	}
	for _, id := range bindings {
		add(id, id, "")
	}
	return View{"name": name, "description": summary, "version_id": id, "version": strconv.Itoa(int(version)),
		"input_modes": modes, "output_modes": []string{"text/plain"}, "skills": skills, "inputs": inputs}
}

func (s CallSource) References(visible *Filter, obs map[string]CallObservation) View {
	items := make([]View, 0, len(s.Composer.Config.Calls))
	for _, ref := range s.Composer.Config.Calls {
		id := text(ref["agent_id"])
		target := View{"id": id, "kind": ref["kind"]}
		item := View{"target": target, "state": "unavailable", "name": nil, "version_id": nil}
		if visible != nil {
			if id == s.Parent || !visible.SeesTarget(text(ref["kind"]), id) {
				item["state"] = "forbidden"
			} else if o, ok := obs[id]; ok && (o.Kind == "" || o.Kind == ref["kind"]) {
				switch o.Reason {
				case "":
					item["state"] = "available"
				case "check_incomplete":
					item["state"] = "unavailable"
				default:
					item["state"] = o.Reason
				}
				if o.Name != "" {
					item["name"] = o.Name
				}
				if o.Version != "" {
					item["version_id"] = o.Version
				}
			}
		}
		items = append(items, item)
	}
	return View{"items": items}
}
