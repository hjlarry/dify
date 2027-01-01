// Package workflow owns the application's graph format and node registry.
package workflow

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func Compiler() engine.Compiler {
	return engine.Compiler{IsEntry: isEntry, Resolve: ResolveNode}
}

func isEntry(typ string) bool {
	switch typ {
	case "start", "trigger-schedule", "trigger-webhook", "trigger-plugin":
		return true
	}
	return false
}

// CompileDSL handles a normalized DSL document or workflow section. Only the
// graph is passed to the kernel. Environment secrets belong to each run.
func CompileDSL(doc []byte, entry string) (*engine.Plan, error) {
	var body struct {
		Workflow struct {
			Graph json.RawMessage `json:"graph"`
		} `json:"workflow"`
		Graph json.RawMessage `json:"graph"`
	}
	if err := json.Unmarshal(doc, &body); err != nil {
		return nil, err
	}
	graph := body.Workflow.Graph
	if graph == nil {
		graph = body.Graph
	}
	if len(graph) == 0 {
		return nil, errors.New("missing workflow graph")
	}
	return Compiler().Compile(graph, entry)
}

// ResolveNode adapts a private copy of the saved data. Keep the stored version,
// since legacy strategy parameters use their own wire format.
func ResolveNode(data map[string]any) (engine.Definition, error) {
	typ, _ := data["type"].(string)
	version, ok := data["version"].(string)
	if !ok {
		version = "1"
	}
	kind := data["agent_node_kind"]
	if typ == "variable-assigner" {
		typ = "variable-aggregator"
	}
	if typ == "agent-v2" && version == "2" && kind == "dify_agent" {
		typ = "agent"
	}
	data["type"] = typ
	def := engine.Definition{Type: typ, Version: "1", Execution: engine.Executable}
	switch typ {
	case "code", "llm", "tool", "http-request":
		def.Retryable = true
	}
	switch {
	case isEntry(typ):
		def.Execution = engine.Root
	case typ == "answer" || typ == "end":
		def.Execution = engine.Response
	case typ == "loop" || typ == "iteration":
		def.Execution = engine.Container
	case typ == "if-else" || typ == "question-classifier":
		def.Execution = engine.Branch
	case typ == "human-input":
		if version != "1" {
			return engine.Definition{}, fmt.Errorf("unsupported human-input version: %s", version)
		}
		def.Execution = engine.Branch
		adaptRecipients(data)
	case typ == "agent":
		if kind == "external_a2a" && version == "2" {
			def.Version, def.WaitType = "2", domain.ExternalAgentWait
			break
		}
		if kind != nil && kind != "dify_agent" {
			return engine.Definition{}, errtext.Errorf("Unsupported Agent node kind: %v", kind)
		}
		if kind == "dify_agent" && version == "2" {
			def.Version = "2"
			if routes, _ := data["agent_output_routes"].(map[string]any); routes["enabled"] == true {
				if data["error_strategy"] == "default-value" {
					return engine.Definition{}, errtext.New("Output routes do not support the node-level default-value error strategy.")
				}
				def.Execution = engine.Branch
			}
		}
	case typ == "assigner":
		if version != "1" {
			def.Version = "2"
		}
	case typ == "tool":
		adaptTool(data)
	default:
		switch typ {
		case "code", "llm", "document-extractor", "http-request", "knowledge-retrieval",
			"knowledge-retrieval-v2", "list-operator", "iteration-start", "loop-start",
			"loop-end", "parameter-extractor", "template-transform", "variable-aggregator":
		default:
			return engine.Definition{}, errtext.Errorf("No class mapping found for node type: %s", typ)
		}
	}
	return def, nil
}
