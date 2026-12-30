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
	return n.exportJob(map[string]any{"binding_type": kind, "package_ref": ref}, config)
}

func (n PortableAgentNode) CopyRosterBinding(agent, config string) error {
	if agent == "" || n.ID == "" {
		return ErrInvalid
	}
	return n.exportJob(map[string]any{"binding_type": "roster_agent", "agent_id": agent}, config)
}
func (n PortableAgentNode) exportJob(binding map[string]any, config string) error {
	job, err := storedWorkflowJob(config)
	if err != nil {
		return err
	}
	n.Data["agent_binding"] = binding
	n.Data["agent_job"] = job
	applyAgentSession(n.Data, job, AgentReference{})
	return nil
}

type NodePackage struct {
	RosterID string
	Ref      string
	Package  AgentPackage
	Job      map[string]any
}

func (n PortableAgentNode) ImportBinding(packages map[string]AgentPackage) (NodePackage, error) {
	b := obj(n.Data["agent_binding"])
	ref := text(b["package_ref"])
	p, ok := packages[ref]
	if !ok || ref == "" || b["binding_type"] != "inline_agent" && b["binding_type"] != "roster_agent" {
		return NodePackage{}, Invalid("Invalid workflow Agent package reference.")
	}
	return n.withImportedJob(NodePackage{Ref: ref, Package: p})
}

func (n PortableAgentNode) withImportedJob(item NodePackage) (NodePackage, error) {
	job, err := workflowJob(n.Data["agent_job"])
	if err != nil {
		return NodePackage{}, Invalid("Invalid workflow Agent job.")
	}
	enabled, _ := job["continue_agent_session"].(bool)
	if err = mergeAgentSession(job, nil, false, &enabled); err != nil {
		return NodePackage{}, err
	}
	item.Job = job
	return item, nil
}

func (g Graph) InstallBinding(id string, ref AgentReference, job map[string]any) (string, error) {
	data := g.nodes[id]
	if data == nil || ref.Kind != "inline_agent" && ref.Kind != "roster_agent" || ref.Agent == "" || ref.Snapshot == "" {
		return "", ErrInvalid
	}
	data["agent_binding"] = map[string]any{"binding_type": ref.Kind, "agent_id": ref.Agent}
	delete(data, "agent_job")
	applyAgentSession(data, job, ref)
	raw, err := json.Marshal(job)
	return string(raw), err
}

// PrepareWorkflowPackages validates all definitions once. A package can be
// referenced by several nodes, each of which receives its own local Agent.
func (d Document) PrepareWorkflowPackages() (map[string]NodePackage, error) {
	if d.Workflow == nil {
		return nil, nil
	}
	packages := map[string]AgentPackage{}
	for ref, raw := range d.Agents {
		p, ok := raw.(AgentPackage)
		if !ok {
			var err error
			p, err = ParseAgentPackage(obj(raw))
			if err != nil {
				return nil, err
			}
		}
		packages[ref] = p
	}
	var nodes map[string]NodePackage
	if len(packages) != 0 || d.PreserveRoster {
		nodes = map[string]NodePackage{}
	}
	for _, n := range d.Workflow.AgentNodes() {
		binding := obj(n.Data["agent_binding"])
		if _, ok := binding["package_ref"]; !ok {
			if d.PreserveRoster && binding["binding_type"] == "roster_agent" {
				id := text(binding["agent_id"])
				if _, dup := nodes[n.ID]; dup || id == "" || n.ID == "" {
					return nil, ErrInvalid
				}
				item, err := n.withImportedJob(NodePackage{RosterID: id})
				if err != nil {
					return nil, err
				}
				nodes[n.ID] = item
				continue
			}
			if len(packages) > 0 && binding["agent_id"] != nil {
				return nil, Invalid("Cannot mix workflow Agent packages with existing Agent IDs.")
			}
			continue
		}
		node, err := n.ImportBinding(packages)
		if err != nil {
			return nil, err
		}
		if _, dup := nodes[n.ID]; dup || n.ID == "" {
			return nil, ErrInvalid
		}
		nodes[n.ID] = node
	}
	return nodes, nil
}

func (p AgentPackage) WorkflowMetadata() (AgentMetadata, error) {
	raw, err := json.Marshal(p.Metadata)
	var meta AgentMetadata
	if err != nil || json.Unmarshal(raw, &meta) != nil {
		return meta, ErrInvalid
	}
	return meta, nil
}
