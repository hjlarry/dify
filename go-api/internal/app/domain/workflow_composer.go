package domain

import "encoding/json"

// Workflow nodes expose the selected version without app-only variables.
// A matching inline shared draft can supply newer files to the live editor.
func NodeComposerSoul(raw, overlay string) (AgentComposer, error) {
	if raw == "" {
		raw = "{}"
	}
	c, err := StoredComposer(raw)
	if err != nil {
		return c, err
	}
	if overlay != "" {
		var draft map[string]any
		if json.Unmarshal([]byte(overlay), &draft) != nil {
			return AgentComposer{}, ErrInvalid
		}
		files := entries(draft["config_files"])
		if files == nil {
			files = []any{}
		}
		c.Soul["config_files"] = files
	}
	c.Soul["app_variables"] = []any{}
	c.Soul["app_features"] = map[string]any{}
	return ParseAgentComposer(c.Input, false)
}

func EffectiveAgentOutputs(job map[string]any) []any {
	outputs := []any{}
	add := func(name, desc string) {
		v := map[string]any{"name": name, "type": "string", "description": desc, "required": name != "text"}
		// Apply the same declared-output defaults to generated fields.
		temp := map[string]any{"declared_outputs": []any{v}}
		composerDefaults(composerValidator().Properties["node_job"], temp)
		outputs = append(outputs, v)
	}
	add("text", "Free-form text answer.")
	if obj(job["output_routes"])["enabled"] == true {
		add("switch", "Selected output route ID.")
	}
	return append(outputs, entries(job["declared_outputs"])...)
}

type NodeComposerState struct {
	App, Workflow, Node    string
	Backing, Revision      string
	Agent, Binding, Impact View
	Snapshot               json.RawMessage
	Build                  AgentBuild
	Soul                   AgentComposer
	Job                    map[string]any
	Operation              *CandidateOperation
}

func (s NodeComposerState) Response() View {
	locked := s.Agent["scope"] == "roster"
	reason := "workflow_only_empty"
	options := []string{"node_job_only"}
	if locked {
		reason = "roster_agent_shared_version"
		options = append(options, "save_to_current_version", "save_as_new_version", "save_as_new_agent")
	} else {
		if s.Binding != nil {
			reason = "workflow_only_agent"
		}
		options = append(options, "save_to_roster")
	}
	out := View{"variant": "workflow", "app_id": s.App, "workflow_id": s.Workflow, "node_id": s.Node, "agent": s.Agent,
		"binding": s.Binding, "active_config_snapshot": s.Snapshot, "agent_soul": s.Soul.Soul, "node_job": s.Job,
		"effective_declared_outputs": EffectiveAgentOutputs(s.Job), "soul_lock": View{"locked": locked, "can_unlock": locked, "reason": reason},
		"save_options": options, "impact_summary": s.Impact, "validation": nil, "config_revision": s.Revision, "candidate_operation": s.Operation,
		"invalid_call_agent_ids": s.Soul.InvalidCalls(), "backing_app_id": nil, "hidden_app_backed": s.Agent["hidden_app_backed"] == true,
		"chat_endpoint": nil, "debug_conversation_id": nil, "debug_conversation_has_messages": s.Build.Messages > 0, "debug_conversation_message_count": s.Build.Messages}
	if s.Backing != "" {
		out["backing_app_id"] = s.Backing
	}
	if id := text(s.Agent["id"]); id != "" {
		out["chat_endpoint"] = "/console/api/agent/" + id + "/chat-messages"
	}
	if s.Build.Conversation != "" {
		out["debug_conversation_id"] = s.Build.Conversation
	}
	return out
}

func (c AgentComposer) NodeBinding() AgentReference {
	b := obj(c.Input["binding"])
	return AgentReference{Kind: text(b["binding_type"]), Agent: text(b["agent_id"]), Snapshot: text(b["current_snapshot_id"])}
}

func (c AgentComposer) VersionNote() *string {
	if note, ok := c.Input["version_note"].(string); ok {
		return &note
	}
	return nil
}

func (s NodeComposerState) Saved(op *CandidateOperation) View {
	s.Operation = op
	out := s.Response()
	s.Soul.Input["node_job"] = s.Job
	out["validation"] = s.Soul.Findings()
	return out
}

func (c AgentComposer) RosterMetadata(identity string) (AgentMetadata, error) {
	var m AgentMetadata
	if c.Input["save_strategy"] == "save_to_roster" {
		if err := json.Unmarshal([]byte(identity), &m); err != nil {
			return m, ErrInvalid
		}
	} else {
		m.Name = "Untitled Agent"
	}
	if name := text(c.Input["new_agent_name"]); name != "" {
		m.Name = name
	}
	if desc, ok := c.Input["description"].(string); ok {
		m.Description = desc
	}
	set := func(key string, field **string) {
		if v, ok := c.Input[key].(string); ok {
			*field = &v
		}
	}
	set("role", &m.Role)
	set("icon_type", &m.IconType)
	set("icon", &m.Icon)
	set("icon_background", &m.IconBackground)
	return m, m.Validate()
}
