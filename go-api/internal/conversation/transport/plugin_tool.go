package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (a API) pluginTool(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	var spec nodes.ToolSpec
	spec.Provider, _ = b["tool_type"].(string)
	spec.ID, _ = b["provider"].(string)
	spec.Name, _ = b["tool"].(string)
	config, ok := b["credential_id"].(string)
	spec.Credential = config
	args, _ := b["tool_parameters"].(fields)
	switch spec.Provider {
	case "builtin", "workflow", "api", "mcp":
	default:
		httpserver.WriteError(w, 400, "invalid_param", "invalid tool type")
		return
	}
	if spec.ID == "" || spec.Name == "" || args == nil || !ok && b["credential_id"] != nil {
		httpserver.WriteError(w, 400, "invalid_param", "invalid tool payload")
		return
	}
	ctx := r.Context()
	rt, err := a.Service.Workflows.PluginTools(actor.Tenant, actor.User, a.Service.Store)
	out := pluginStream{w}
	var writeErr error
	if err == nil {
		err = rt.InvokePlugin(ctx, spec, args, func(m provider.ToolMessage) error {
			writeErr = out.send(fields{"type": m.Type, "message": m.Message, "meta": m.Meta})
			return writeErr
		})
	}
	if err != nil && ctx.Err() == nil && writeErr == nil {
		_ = out.frame(nil, "Tool invocation failed.")
	}
}
