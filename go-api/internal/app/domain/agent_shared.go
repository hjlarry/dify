package domain

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var ErrCallTarget = ComposerError("Invalid agent composer config.")

type CandidateOperation struct {
	Key      string `json:"idempotency_key"`
	Target   string `json:"candidate_agent_id"`
	Kind     string `json:"candidate_kind"`
	Applied  bool   `json:"applied"`
	Revision string `json:"config_revision"`
}

func (c AgentComposer) Expected() string { return text(c.Input["expected_config_revision"]) }

func (c AgentComposer) Operation() (*CandidateOperation, error) {
	if c.Input["save_strategy"] != "add_call_agent" {
		return nil, nil
	}
	id, key := text(c.Input["candidate_agent_id"]), text(c.Input["idempotency_key"])
	if id == "" || key == "" || c.Expected() == "" {
		return nil, ComposerError("Adding a Call agent requires a target, operation key, and config revision.")
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil, ErrInvalid
	}
	kind := text(c.Input["candidate_kind"])
	if !CallKind(kind) {
		return nil, ErrCallTarget
	}
	return &CandidateOperation{Target: parsed.String(), Key: key, Kind: kind}, nil
}

func (c AgentComposer) ValidateAppSave() error {
	if c.Input["variant"] != "agent_app" {
		return ComposerParameterError("Agent composer endpoint only accepts agent_app variant")
	}
	if c.Input["save_strategy"] == "add_call_agent" {
		_, err := c.Operation()
		return err
	}
	if c.Input["save_strategy"] != "save_to_current_version" {
		return ComposerError("Agent composer only saves the normal draft. Use the publish endpoint to create a version.")
	}
	if c.Soul == nil {
		return ComposerParameterError("agent_soul is required")
	}
	return nil
}

// Read stored configurations without applying save-only mutations, including
// the generation of IDs for legacy CLI tools.
func StoredComposer(raw string) (AgentComposer, error) {
	var soul map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&soul) != nil || soul == nil {
		return AgentComposer{}, ErrInvalid
	}
	return ParseAgentComposer(map[string]any{"variant": "agent_app", "save_strategy": "save_to_current_version", "agent_soul": soul}, false)
}

func (c AgentComposer) InvalidCalls() []string {
	seen := map[string]bool{}
	for _, item := range c.Config.Calls {
		seen[text(item["agent_id"])] = true
	}
	ids := []string{}
	mentions, _ := run.PromptMentions(c.Config.Prompt.System)
	for _, m := range mentions {
		if m.Kind == "agent" && !seen[m.AgentID()] {
			ids = append(ids, m.AgentID())
			seen[m.AgentID()] = true
		}
	}
	return ids
}

type AgentDraftChange struct {
	Config  string
	Managed bool
	Targets []run.CallTarget
}

func (c AgentComposer) SharedChange(current AgentComposer, op *CandidateOperation) (AgentDraftChange, error) {
	before := current.Config
	next := maps.Clone(c.Soul)
	if op != nil {
		next = maps.Clone(current.Soul)
	} else {
		for _, key := range []string{"config_files", "call_agents", "allow_temporary_agents"} {
			if !c.Supplied[key] {
				next[key] = current.Soul[key]
			}
		}
	}
	refs := slices.Clone(entries(next["call_agents"]))
	previous, byID := map[string]string{}, map[string]string{}
	for _, ref := range before.Calls {
		previous[text(ref["agent_id"])] = text(ref["kind"])
	}
	for _, raw := range refs {
		ref := obj(raw)
		byID[text(ref["agent_id"])] = text(ref["kind"])
	}
	add := func(id, kind string) {
		refs = append(refs, map[string]any{"agent_id": id, "kind": kind})
		byID[id] = kind
	}
	targets := []run.CallTarget{}
	if op != nil {
		if kind, exists := byID[op.Target]; exists {
			if kind != op.Kind {
				return AgentDraftChange{}, ErrCallTarget
			}
		} else {
			op.Applied = true
			add(op.Target, op.Kind)
		}
		targets = append(targets, run.CallTarget{ID: op.Target, Kind: op.Kind})
	} else {
		// Only newly typed mentions imply a new candidate. Removing a candidate
		// while retaining its old mention must leave a visible unresolved ID.
		counts := map[string]int{}
		old, _ := run.PromptMentions(before.Prompt.System)
		for _, m := range old {
			if m.Kind == "agent" {
				counts[m.AgentID()]++
			}
		}
		mentions, _ := run.PromptMentions(c.Config.Prompt.System)
		for _, m := range mentions {
			if m.Kind != "agent" {
				continue
			}
			id := m.AgentID()
			counts[id]--
			if counts[id] < 0 && byID[id] == "" {
				if uuid.Validate(id) != nil {
					return AgentDraftChange{}, ErrCallTarget
				}
				add(id, "dify")
			}
		}
		for _, raw := range refs {
			id, kind := text(obj(raw)["agent_id"]), text(obj(raw)["kind"])
			if previous[id] != kind {
				if !CallKind(kind) {
					return AgentDraftChange{}, ErrCallTarget
				}
				targets = append(targets, run.CallTarget{ID: id, Kind: kind})
			}
		}
	}
	next["call_agents"] = refs
	managed := op != nil || !reflect.DeepEqual(refs, current.Soul["call_agents"]) || before.Temporary != (next["allow_temporary_agents"] == true) ||
		!slices.Equal(run.AgentMentionTokens(before.Prompt.System), run.AgentMentionTokens(c.Config.Prompt.System))
	data, err := json.Marshal(next)
	return AgentDraftChange{Config: string(data), Managed: managed, Targets: targets}, err
}

func (c AgentComposer) CheckRevision(revision string, managed, changing bool) error {
	if expected := c.Expected(); expected != "" {
		if expected != revision {
			return ErrAgentChanged
		}
	} else if managed || changing {
		return ErrAgentChanged
	}
	return nil
}

func (c AgentComposer) SameConfig(raw string) bool {
	other, err := StoredComposer(raw)
	if err != nil {
		return false
	}
	// Normalize numbers supplied by schema defaults and by the JSON decoder.
	a, _ := json.Marshal(c.Soul)
	b, _ := json.Marshal(other.Soul)
	return string(a) == string(b)
}

type ComposerFindings struct {
	Warnings     []View `json:"warnings"`
	Placeholders []View `json:"knowledge_retrieval_placeholder"`
}

func (c AgentComposer) Findings() ComposerFindings {
	result := ComposerFindings{Warnings: []View{}, Placeholders: []View{}}
	soul := c.Config
	// Disabled declarations still exist in the editor.
	soul.Tools.Dify = nil
	for _, raw := range entries(obj(c.Soul["tools"])["dify_tools"]) {
		soul.Tools.Dify = append(soul.Tools.Dify, obj(raw))
	}
	missing := c.InvalidCalls()
	mentions, malformed := run.PromptMentions(soul.Prompt.System)
	for _, m := range mentions {
		switch m.Kind {
		case "skill", "file", "node_output", "output":
			continue
		case "agent":
			if !slices.Contains(missing, m.AgentID()) {
				continue
			}
		case "knowledge":
			if soul.ResolveMention(m.Kind, m.ID) == "" {
				label := m.Label
				if label == "" {
					chars := []rune(m.ID)
					label = "Knowledge " + string(chars[:min(len(chars), 8)])
				}
				result.Placeholders = append(result.Placeholders, View{"id": m.ID, "placeholder_name": label})
			}
			continue
		default:
			if soul.ResolveMention(m.Kind, m.ID) != "" {
				continue
			}
		}
		result.Warnings = append(result.Warnings, View{"code": "mention_target_missing", "surface": "agent_soul", "kind": m.Kind, "id": m.ID,
			"message": m.Kind + " mention (id=" + m.ID + ") does not match any configured item."})
	}
	for _, raw := range malformed {
		result.Warnings = append(result.Warnings, View{"code": "mention_malformed", "surface": "agent_soul", "kind": nil, "id": nil,
			"message": "mention-shaped marker " + graphLiteral(raw) + " is malformed and will be degraded to plain text at runtime."})
	}
	return result
}

func (c AgentComposer) DelegationChanged(other AgentComposer) bool {
	a, b := c.Config, other.Config
	return a.Temporary != b.Temporary || (len(a.Calls)+len(b.Calls) > 0 && !reflect.DeepEqual(a.Calls, b.Calls)) ||
		!slices.Equal(run.AgentMentionTokens(a.Prompt.System), run.AgentMentionTokens(b.Prompt.System))
}
