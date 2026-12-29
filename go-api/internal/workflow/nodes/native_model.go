package nodes

import (
	"context"
	"encoding/json"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func NativeProvider(model domain.AgentModel) (provider.ID, error) {
	id, err := provider.ParseID(model.Provider)
	if err != nil {
		return provider.ID{}, err
	}
	plugin, _, _ := strings.Cut(model.Plugin, ":")
	plugin, _, _ = strings.Cut(plugin, "@")
	if strings.Count(plugin, "/") == 2 {
		legacy, err := provider.ParseID(plugin)
		if err != nil {
			return provider.ID{}, err
		}
		plugin = legacy.Plugin
	}
	if strings.Contains(model.Provider, "/") && id.Plugin != plugin {
		return provider.ID{}, provider.ErrPluginIdentity
	}
	id.Plugin = plugin
	return id, id.Check("")
}

func NativeModel(ctx context.Context, rt ModelRuntime, tenant string, model domain.AgentModel) (domain.AgentLayer, bool, error) {
	id, err := NativeProvider(model)
	if err != nil {
		return domain.AgentLayer{}, false, err
	}
	call, err := rt.prepare(ctx, engine.Invocation{}, modelConfig{Provider: id.String(), Name: model.Model, Mode: "chat"})
	if err != nil {
		return domain.AgentLayer{}, false, err
	}
	if tenant == "" || call.req.Tenant != tenant {
		return domain.AgentLayer{}, false, provider.ErrPluginIdentity
	}
	modes := []string{}
	for _, feature := range []string{"vision", "audio", "video", "document"} {
		if call.schema.supports(feature) {
			modes = append(modes, feature)
		}
	}
	var window any
	if props, ok := call.declaration["model_properties"].(engine.Fields); ok {
		b, err := json.Marshal(props["context_size"])
		var size int64
		if err == nil && json.Unmarshal(b, &size) == nil && size > 0 {
			window = size
		}
	}
	return domain.AgentLayer{Name: "llm", Config: engine.Fields{"execution_context": "execution_context", "plugin_id": id.Plugin, "model_provider": id.Name, "model": model.Model, "model_settings": model.ModelSettings(), "context_window_tokens": window, "supported_modalities": modes}}, call.schema.supports("vision"), nil
}
