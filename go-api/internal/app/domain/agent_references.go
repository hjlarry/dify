package domain

import (
	"github.com/google/uuid"
)

type CallObservation struct {
	Name, Reason, Version string
	Card                  View
}

type CallFinding struct {
	ID, Kind, Name, Reason string
}

type CallReport struct {
	Source, Name, Maintainer string
	Node, SourceVersion      string
	Inline                   bool
	Findings                 []CallFinding
}

func (r *CallReport) Error() string { return "Agent publication blocked by delegation references" }

func (c AgentComposer) CallTargets(self string) []string {
	var ids []string
	for _, item := range c.Config.Calls {
		if id := text(item["agent_id"]); id != self && item["kind"] == "dify" {
			ids = append(ids, id)
		}
	}
	return ids
}

// CallFindings checks direct saved candidates, including unused entries.
// Unavailable observations are distinct from a confirmed deleted Agent.
func (c AgentComposer) CallFindings(self string, observations map[string]CallObservation) []CallFinding {
	var findings []CallFinding
	for _, id := range c.InvalidCalls() {
		// Never include arbitrary text from a broken prompt token in a response.
		ref := ""
		if v, err := uuid.Parse(id); err == nil {
			ref = v.String()
		}
		findings = append(findings, CallFinding{ID: ref, Reason: "not_configured"})
	}
	for _, item := range c.Config.Calls {
		id, kind := text(item["agent_id"]), text(item["kind"])
		obs, ok := observations[id]
		if id == self {
			obs = CallObservation{Reason: "forbidden"}
		} else if !ok || kind != "dify" {
			obs = CallObservation{Reason: "check_incomplete"}
		}
		if obs.Reason != "" {
			findings = append(findings, CallFinding{ID: id, Kind: kind, Name: obs.Name, Reason: obs.Reason})
		}
	}
	return findings
}

func (r *CallReport) Response(visible Filter, editable bool) (int, View) {
	canSee := visible.SeesAgent
	var source, owner, node, version any
	if r.Node != "" {
		node = r.Node
	}
	if r.SourceVersion != "" {
		version = r.SourceVersion
	}
	if r.Inline || canSee(r.Source) {
		source = r.Name
		if r.Maintainer != "" {
			owner = r.Maintainer
		}
	}
	findings := make([]View, 0, len(r.Findings))
	incomplete := false
	for _, f := range r.Findings {
		var ref any
		if f.ID != "" {
			var kind, name any
			if f.Kind != "" {
				kind = f.Kind
			}
			if f.Name != "" && canSee(f.ID) {
				name = f.Name
			}
			ref = View{"id": f.ID, "kind": kind, "name": name}
		}
		fix := View{"kind": "contact_maintainer", "agent_id": nil, "maintainer_id": nil, "node_id": nil}
		edit := false
		switch {
		case f.Reason == "check_incomplete":
			incomplete = true
			fix["kind"] = "retry"
		case editable && r.Inline:
			edit = true
			fix["kind"] = "workflow_node"
			fix["node_id"] = r.Node
		case editable && canSee(r.Source):
			edit = true
			fix["kind"] = "agent_config"
			fix["agent_id"] = r.Source
		default:
			fix["maintainer_id"] = owner
		}
		findings = append(findings, View{"source_agent_id": r.Source, "source_agent_name": source, "source_snapshot_id": version, "node_id": node,
			"node_title": nil, "reason": f.Reason, "reference": ref, "can_edit": edit, "fix": fix})
	}
	status, code, message := 400, "bad_request", "An Agent referenced by this configuration is unavailable. Fix the references before publishing."
	details := View{"status": "invalid", "reason": "invalid_call_agent_references", "retryable": incomplete, "findings": findings}
	if incomplete {
		status, code, message = 503, "internal_server_error", "Call Agent check incomplete. Try again before publishing."
		details["status"], details["reason"] = "incomplete", "check_incomplete"
	}
	return status, View{"code": code, "status": status, "message": message, "details": details}
}
