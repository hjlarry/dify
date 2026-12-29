package domain

import _ "embed"

// Matches the initial editor layout in 1.21.1 services/app/console_gateway.py.
// Leave the model unconfigured until the author selects one in the workspace.
//
//go:embed chatflow_starter.json
var chatflowStarter string

func StarterDraft(mode string) (*Draft, error) {
	var graph string
	switch mode {
	case "workflow":
		graph = `{"nodes":[],"edges":[]}`
	case "advanced-chat":
		graph = chatflowStarter
	default:
		return nil, ErrInvalid
	}
	return &Draft{Graph: []byte(graph), Features: []byte(`{"retriever_resource":{"enabled":true}}`), Force: true}, nil
}
