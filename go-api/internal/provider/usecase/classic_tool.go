package usecase

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// ClassicToolForm describes fixed parameters only. An LLM argument is never
// a place to persist a secret. A runtime declaration supersedes the static
// one for a field with the same name.
func (s *Service) ClassicToolForm(ctx context.Context, sc domain.Scope, app string, ref domain.ToolRef, name, credential string) (map[string]domain.Field, error) {
	if credential != "" && uuid.Validate(credential) != nil {
		return nil, domain.ErrInvalid
	}
	fields := map[string]domain.Field{}
	add := func(key, form, kind string) error {
		if key == "" || kind == "" {
			return domain.ErrProtocol
		}
		if form == "form" {
			fields[key] = domain.Field{Key: key, Secret: kind == "secret-input"}
		}
		return nil
	}
	if ref.Kind != "plugin" && (ref.Kind != "builtin" || domain.IsBundled(ref.ID)) {
		catalog, err := s.AgentDeclarations(ctx, sc, ref.Kind, ref.ID)
		if err != nil {
			return nil, err
		}
		for _, action := range catalog.Actions {
			if action.Name == name {
				for _, p := range action.Parameters {
					if err = add(p.Name, p.Form, p.Type); err != nil {
						return nil, err
					}
				}
				return fields, nil
			}
		}
		return nil, domain.ErrMissing
	}
	id, err := domain.ToolID(ref.ID)
	if err != nil {
		return nil, domain.ErrMissing
	}
	p, err := s.Daemon.ToolProvider(ctx, sc.Tenant, id)
	if err != nil {
		return nil, err
	}
	if p.ID != id || id.Check(p.Identifier) != nil {
		return nil, domain.ErrPluginIdentity
	}
	tool, err := p.Tool(name)
	if err != nil {
		return nil, err
	}
	params := domain.ToolObjects(tool["parameters"])
	if tool["has_runtime_parameters"] == true {
		req, err := s.resolveDeclaredTool(ctx, sc, p, name, credential)
		if err != nil {
			return nil, err
		}
		req.App = app
		runtime, err := s.Daemon.ToolParameters(ctx, req)
		if err != nil {
			return nil, err
		}
		params = append(params, runtime...)
	}
	for _, param := range params {
		key, _ := param["name"].(string)
		form, _ := param["form"].(string)
		kind, _ := param["type"].(string)
		if err = add(key, form, kind); err != nil {
			return nil, err
		}
	}
	return fields, nil
}
