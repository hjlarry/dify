package domain

import (
	"encoding/json"
	"strings"
)

// workflowJob uses the editor's saved-job schema. Portable graphs may
// carry an old session generation. Only a local save can assign a new one.
func workflowJob(raw any) (map[string]any, error) {
	job := obj(raw)
	if job == nil {
		// The DSL reader treats an omitted or empty job as the default job.
		switch v := raw.(type) {
		case []any:
			if len(v) != 0 {
				return nil, ErrInvalid
			}
		case json.Number:
			if n, err := v.Float64(); err != nil || n != 0 {
				return nil, ErrInvalid
			}
		default:
			if raw != nil && raw != false && raw != "" && raw != 0 && raw != float64(0) {
				return nil, ErrInvalid
			}
		}
		job = map[string]any{}
	}
	if v, ok := job["continue_agent_session"]; ok {
		if _, valid := v.(bool); !valid {
			return nil, ErrInvalid
		}
	}
	for _, name := range []string{"previous_node_output_refs", "declared_outputs", "human_contacts"} {
		if _, ok := job[name]; !ok {
			job[name] = []any{}
		}
	}
	schema := composerValidator().Properties["node_job"]
	coerceClassic(schema, job)
	if !normalizeNodeJob(job) || schema.Validate(job) != nil {
		return nil, ErrInvalid
	}
	composerDefaults(schema, job)
	return job, nil
}

func storedWorkflowJob(raw string) (map[string]any, error) {
	var job map[string]any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if d.Decode(&job) != nil || job == nil {
		return nil, ErrInvalid
	}
	return workflowJob(job)
}

// PortableAgentNode identifies a native node in canvas order. Raw graph
// bindings are hints. Only the saved workflow binding supplies an export.
type PortableAgentNode struct {
	ID   string
	Data map[string]any
}

func (w *WorkflowDocument) AgentNodes() []PortableAgentNode {
	if w == nil {
		return nil
	}
	var out []PortableAgentNode
	for _, raw := range entries(w.Graph["nodes"]) {
		node := obj(raw)
		data := obj(node["data"])
		if (data["type"] == "agent" || data["type"] == "agent-v2") && data["version"] == "2" && data["agent_node_kind"] == "dify_agent" {
			out = append(out, PortableAgentNode{ID: text(node["id"]), Data: data})
		}
	}
	return out
}

func (n PortableAgentNode) ExportBinding(kind, ref, config string) error {
	if kind != "inline_agent" && kind != "roster_agent" || ref == "" || n.ID == "" {
		return ErrInvalid
	}
	job, err := storedWorkflowJob(config)
	if err != nil {
		return err
	}
	n.Data["agent_binding"] = map[string]any{"binding_type": kind, "package_ref": ref}
	n.Data["agent_job"] = job
	applyAgentSession(n.Data, job, AgentReference{})
	return nil
}

type NodePackage struct {
	Ref     string
	Package AgentPackage
	Job     map[string]any
}

func (n PortableAgentNode) ImportBinding(packages map[string]AgentPackage) (NodePackage, error) {
	b := obj(n.Data["agent_binding"])
	ref := text(b["package_ref"])
	p, ok := packages[ref]
	if !ok || ref == "" || b["binding_type"] != "inline_agent" && b["binding_type"] != "roster_agent" {
		return NodePackage{}, Invalid("Invalid workflow Agent package reference.")
	}
	job, err := workflowJob(n.Data["agent_job"])
	if err != nil {
		return NodePackage{}, Invalid("Invalid workflow Agent job.")
	}
	enabled, _ := job["continue_agent_session"].(bool)
	if err = mergeAgentSession(job, nil, false, &enabled); err != nil {
		return NodePackage{}, err
	}
	return NodePackage{Ref: ref, Package: p, Job: job}, nil
}

func (g Graph) InstallBinding(id string, ref AgentReference, job map[string]any) (string, error) {
	data := g.nodes[id]
	if data == nil || ref.Kind != "inline_agent" || ref.Agent == "" || ref.Snapshot == "" {
		return "", ErrInvalid
	}
	data["agent_binding"] = map[string]any{"binding_type": ref.Kind}
	delete(data, "agent_job")
	applyAgentSession(data, job, ref)
	raw, err := json.Marshal(job)
	return string(raw), err
}
