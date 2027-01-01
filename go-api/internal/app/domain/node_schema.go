package domain

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"maps"
	"slices"
)

// The retained 1.21.1 authoring contracts, indexed by node type and version.
// Captured from node_data_type(...).model_json_schema() on Graphon 0.10.0,
// selecting DifyAgentNode for agent v2 and the v1 form for human input.
//
//go:embed node_schemas.json
var schemaSource []byte

// ExternalAgentNodeData.model_json_schema() from the same 1.21.1 release.
// It shares the agent/2 registration and is selected by agent_node_kind.
//
//go:embed external_node_schema.json
var externalNodeSchema []byte

var nodeSchemas = func() map[string]map[string]json.RawMessage {
	var schemas map[string]map[string]json.RawMessage
	if err := json.Unmarshal(schemaSource, &schemas); err != nil {
		panic(err)
	}
	return schemas
}()

type NodeType struct {
	Type    string `json:"type"`
	Version string `json:"version"`
}

func NodeTypes() []NodeType {
	types := make([]NodeType, 0, len(nodeSchemas))
	for _, name := range slices.Sorted(maps.Keys(nodeSchemas)) {
		types = append(types, NodeType{name, slices.Max(slices.Collect(maps.Keys(nodeSchemas[name])))})
	}
	return types
}

func (n NodeType) Schema() json.RawMessage { return bytes.Clone(nodeSchemas[n.Type][n.Version]) }
