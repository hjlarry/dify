package domain

import (
	"fmt"
	"maps"
	"strings"

	"golang.org/x/text/cases"
)

// CallRelease carries the immutable target privately. Only the declared
// inputs and skill identities belong in the model-facing candidate list.
type CallRelease struct {
	Agent, App, Creator, Name, Snapshot, Summary, Home string
	Config                                             string         `json:"-"`
	Soul                                               AgentSoul      `json:"-"`
	ExternalCard                                       map[string]any `json:"-"`
	SkillIDs                                           []string
}

func (r CallRelease) SupportsFiles() bool {
	for _, v := range r.Soul.AppVariables {
		switch v.Type {
		case "file", "file-list", "files":
			return true
		}
	}
	return false
}

func (r CallRelease) card(name string) map[string]any {
	if r.ExternalCard != nil {
		card := maps.Clone(r.ExternalCard)
		delete(card, "version")
		card["target_id"], card["target_kind"], card["name"] = r.Agent, "external", name
		return card
	}
	inputs, skills := []any{}, []any{}
	inputModes := []string{"text/plain"}
	if r.SupportsFiles() {
		inputModes = append(inputModes, "application/octet-stream")
	}
	for _, item := range r.Soul.AppVariables {
		inputs = append(inputs, map[string]any{"name": item.Name, "type": item.Type, "required": item.Required, "label": item.Name})
	}
	addSkill := func(id, name, description string) {
		skills = append(skills, map[string]any{"id": id, "name": name, "description": description, "examples": []string{}, "input_modes": []string{}, "output_modes": []string{}})
	}
	for _, ref := range r.Soul.Skills {
		if !ref.Missing {
			addSkill("config:"+ref.Name, ref.Name, ref.Description)
		}
	}
	for _, id := range r.SkillIDs {
		addSkill(id, id, "")
	}
	return map[string]any{"target_id": r.Agent, "target_kind": "dify", "name": name, "description": r.Summary, "version_id": r.Snapshot,
		"input_modes": inputModes, "output_modes": []string{"text/plain"}, "inputs": inputs, "skills": skills}
}

// CallLayer receives only authorized releases, in target ID order. Reserve
// unique names first so duplicate aliases cannot shadow another target.
func CallLayer(capability string, temporary bool, releases []CallRelease) (AgentLayer, map[string]string) {
	fold := cases.Fold()
	key := func(s string) string { return fold.String(strings.TrimSpace(s)) }
	counts := map[string]int{}
	for _, r := range releases {
		counts[key(r.Name)]++
	}
	names := map[string]string{}
	cards := make([]any, 0, len(releases))
	for _, r := range releases {
		name := r.Name
		if counts[key(name)] > 1 {
			kind := "dify"
			if r.ExternalCard != nil {
				kind = "external"
			}
			suffix := kind + " " + r.Agent[max(0, len(r.Agent)-8):]
			name = r.Name + " (" + suffix + ")"
			for n := 2; counts[key(name)] > 0; n++ {
				name = fmt.Sprintf("%s (%s #%d)", r.Name, suffix, n)
			}
			counts[key(name)] = 1
		}
		names[r.Agent] = name
		cards = append(cards, r.card(name))
	}
	return AgentLayer{Name: "agent_call", Config: map[string]any{"capability": capability, "candidates": cards, "allow_temporary": temporary}}, names
}

type CallActor struct {
	RootApp, Entry, Linked, Member, Maintainer, Creator string
	API, Site                                           bool
}

type CallError string

func (e CallError) Error() string { return string(e) }

const (
	ErrCallPolicy        CallError = "policy_unavailable"
	ErrCallParentDenied  CallError = "parent_access_denied"
	ErrTargetForbidden   CallError = "forbidden"
	ErrTargetUnavailable CallError = "unavailable"
	ErrPinUnavailable    CallError = "version_unavailable"
)
