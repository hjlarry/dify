package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

type ExternalRebind struct {
	Target   string `json:"target_agent_id"`
	Hash     string `json:"expected_hash"`
	Matching bool   `json:"include_matching"`
}

type ExternalBindingStore interface {
	RebindExternal(context.Context, Scope, string, ExternalRebind) (View, error)
}

// The portable identity never includes an endpoint, connection revision,
// credential or conversation. Names are display-only.
type ExternalReference struct {
	Version   int    `json:"schema_version"`
	Workspace string `json:"workspace_id"`
	Agent     string `json:"agent_id"`
	Name      string `json:"display_name"`
}

type ExternalBinding struct {
	Agent, Epoch string
	Original     *ExternalReference
}

func (b ExternalBinding) Values() map[string]any {
	return map[string]any{"binding_type": "roster_agent", "agent_id": externalNullable(b.Agent), "binding_epoch": externalNullable(b.Epoch), "original_reference": b.Original}
}

var referenceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

func DecodeExternalReference(raw []byte) (*ExternalReference, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	ref := &ExternalReference{Version: 1}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(ref) != nil || ref.Version != 1 || !referenceID.MatchString(ref.Workspace) || !referenceID.MatchString(ref.Agent) || utf8.RuneCountInString(ref.Name) > 255 {
		return nil, ErrExternalInput
	}
	return ref, nil
}

func ExternalNode(data map[string]any) bool {
	return data["type"] == "agent" && fmt.Sprint(data["version"]) == "2" && data["agent_node_kind"] == "external_a2a"
}

func (w *WorkflowDocument) ExternalNodes() []PortableAgentNode {
	if w == nil {
		return nil
	}
	var nodes []PortableAgentNode
	for _, raw := range entries(w.Graph["nodes"]) {
		node := obj(raw)
		data := obj(node["data"])
		if ExternalNode(data) {
			nodes = append(nodes, PortableAgentNode{ID: text(node["id"]), Data: data})
		}
	}
	return nodes
}

func (n PortableAgentNode) ExternalBinding() (ExternalBinding, error) {
	var b ExternalBinding
	binding := obj(n.Data["agent_binding"])
	if n.ID == "" || n.Data["agent_binding"] != nil && binding == nil {
		return b, ErrExternalInput
	}
	if binding == nil {
		return b, nil
	}
	if !onlyKeys(binding, "binding_type", "agent_id", "binding_epoch", "original_reference", "current_snapshot_id") ||
		binding["binding_type"] != nil && binding["binding_type"] != "roster_agent" || binding["current_snapshot_id"] != nil {
		return b, ErrExternalInput
	}
	b.Agent, b.Epoch = text(binding["agent_id"]), text(binding["binding_epoch"])
	if binding["agent_id"] != nil && uuid.Validate(b.Agent) != nil {
		return b, ErrExternalInput
	}
	raw, err := json.Marshal(binding["original_reference"])
	if err != nil {
		return b, ErrExternalInput
	}
	b.Original, err = DecodeExternalReference(raw)
	return b, err
}

func (g Graph) ExternalNode(id string) PortableAgentNode {
	return PortableAgentNode{ID: id, Data: g.nodes[id]}
}

func (n PortableAgentNode) MakeExternalPortable(original *ExternalReference) error {
	job, err := ParseExternalJob(n.Data)
	if err != nil {
		return err
	}
	next := map[string]any{"agent_binding": map[string]any{"binding_type": "roster_agent", "original_reference": original}}
	for _, key := range []string{"type", "version", "agent_node_kind", "title", "desc", "error_strategy", "default_value", "retry_config", "_isInIteration", "_isInLoop", "iteration_id", "loop_id"} {
		if v, present := n.Data[key]; present {
			next[key] = v
		}
	}
	for k, v := range job.Values {
		if k != "schema_version" {
			next[k] = v
		}
	}
	clear(n.Data)
	for k, v := range next {
		n.Data[k] = v
	}
	return nil
}

func (g Graph) CheckExternalNode(id string, agent, epoch string, job []byte) error {
	data := g.nodes[id]
	if !ExternalNode(data) || agent == "" || epoch == "" {
		return Invalid("Select an external agent before running or publishing.")
	}
	parsed, err := ParseExternalJob(data)
	if err != nil {
		return err
	}
	if strings.TrimSpace(parsed.Task) == "" {
		return Invalid("Enter a task for this agent.")
	}
	if !parsed.Matches(job) {
		return Invalid("The persisted external node job does not match the graph.")
	}
	return g.validateRefs(id, promptRefs(parsed.Task))
}

func (n PortableAgentNode) ProjectExternalJob(raw []byte) error {
	var data map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&data) != nil || data == nil {
		return ErrExternalInput
	}
	for _, k := range []string{"agent_task", "agent_declared_outputs", "external_wait"} {
		if value, set := data[k]; set {
			n.Data[k] = value
		}
	}
	return nil
}

func (g Graph) MatchingExternal(node string, matching bool) ([]string, error) {
	selected := g.ExternalNode(node)
	if !ExternalNode(selected.Data) {
		return nil, Invalid("The selected external workflow node is missing.")
	}
	b, err := selected.ExternalBinding()
	if err != nil {
		return nil, err
	}
	ids := []string{node}
	if matching && b.Original != nil {
		for _, id := range g.External {
			if id == node {
				continue
			}
			other, err := g.ExternalNode(id).ExternalBinding()
			if err != nil {
				return nil, err
			}
			if other.Agent == "" && other.Original != nil && other.Original.Workspace == b.Original.Workspace && other.Original.Agent == b.Original.Agent {
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}
