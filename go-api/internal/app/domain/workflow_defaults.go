package domain

import (
	_ "embed"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/platform/config"
)

// Static entries are the serializable defaults from the pinned Graphon
// classes. Human input v1 has no default block configuration.
//
//go:embed workflow_defaults.json
var workflowDefaults []byte

// WorkflowDefaults returns a fresh set for each caller.
func WorkflowDefaults(opts config.HTTPNode) map[string]map[string]any {
	var nodes map[string]map[string]any
	if err := json.Unmarshal(workflowDefaults, &nodes); err != nil {
		panic(err)
	}
	httpNode := nodes["http-request"]
	cfg := httpNode["config"].(map[string]any)
	cfg["ssl_verify"] = opts.Verify
	cfg["timeout"] = map[string]any{"connect": opts.Connect, "read": opts.Read, "write": opts.Write, "max_connect_timeout": opts.Connect, "max_read_timeout": opts.Read, "max_write_timeout": opts.Write}
	httpNode["retry_config"].(map[string]any)["max_retries"] = opts.Retries
	return nodes
}

// CompleteNodeConfig fills nested defaults for schema inspection only.
func CompleteNodeConfig(name string, cfg map[string]any) {
	if name == "http-request" {
		if auth, ok := cfg["authorization"].(map[string]any); ok {
			auth["config"] = nil
		}
		if body, ok := cfg["body"].(map[string]any); ok {
			body["data"] = []any{}
		}
	}
}
