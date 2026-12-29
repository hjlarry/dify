package usecase

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type ClassicCatalog interface {
	LLMMode(context.Context, provider.Scope, provider.Target) (string, error)
	ClassicToolForm(context.Context, provider.Scope, string, provider.ToolRef, string, string) (map[string]provider.Field, error)
}

type classicToolKey struct {
	provider.ToolRef
	name string
}

func classicKey(tool map[string]any) classicToolKey {
	var key classicToolKey
	key.Kind, _ = tool["provider_type"].(string)
	key.ID, _ = tool["provider_id"].(string)
	key.name, _ = tool["tool_name"].(string)
	return key
}

func (s *Service) classicFields(ctx context.Context, sc domain.Scope, tool map[string]any) (map[string]provider.Field, error) {
	key := classicKey(tool)
	if s.Classic == nil || key.ID == "" || key.Kind == "" || key.name == "" {
		return nil, domain.ErrInvalid
	}
	credential, _ := tool["credential_id"].(string)
	return s.Classic.ClassicToolForm(ctx, provider.Scope{Tenant: sc.Tenant, Account: sc.Account}, sc.App, key.ToolRef, key.name, credential)
}

// Tool form masks differ from the masks used on provider credentials.
func classicMask(plain string) string {
	r := []rune(plain)
	if len(r) <= 6 {
		return strings.Repeat("*", len(r))
	}
	return string(r[:2]) + strings.Repeat("*", len(r)-4) + string(r[len(r)-2:])
}

func classicPlaceholder(input string) bool {
	if input == "" {
		return false
	}
	r := []rune(input)
	return input == provider.Hidden || strings.Trim(input, "*") == "" || len(r) > 6 && strings.Trim(string(r[2:len(r)-2]), "*") == ""
}

func (s *Service) classicMasks(ctx context.Context, tenant string, params map[string]any, secrets []string) (provider.Credentials, error) {
	if s.Vault == nil {
		return nil, provider.ErrCredentials
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	values, err := s.Vault.Decrypt(ctx, tenant, string(raw), secrets)
	if err != nil {
		return nil, err
	}
	for _, name := range secrets {
		if value, ok := values[name].(string); ok {
			values[name] = classicMask(value)
		}
	}
	return values, nil
}

// Always discard parameters before resolving the current declaration.
// A deleted provider, missing tenant key or removed parameter cannot expose
// a stored secret on an app or conversation detail response.
func (s *Service) maskClassicTools(ctx context.Context, sc domain.Scope, item domain.View) {
	model, _ := item["model_config"].(domain.View)
	agent, _ := model["agent_mode"].(map[string]any)
	if raw, ok := model["agent_mode"].(json.RawMessage); ok {
		if json.Unmarshal(raw, &agent) != nil {
			agent = nil
		}
		model["agent_mode"] = agent
	}
	tools, _ := agent["tools"].([]any)
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		if _, ok := tool["tool_parameters"]; !ok {
			continue
		}
		params, _ := tool["tool_parameters"].(map[string]any)
		tool["tool_parameters"] = map[string]any{}
		if len(params) == 0 {
			continue
		}
		fields, err := s.classicFields(ctx, sc, tool)
		if err != nil {
			continue
		}
		visible := map[string]any{}
		var secrets []string
		for name, value := range params {
			if field, ok := fields[name]; ok {
				visible[name] = value
				if field.Secret {
					secrets = append(secrets, name)
				}
			}
		}
		if len(secrets) > 0 {
			masked, err := s.classicMasks(ctx, sc.Tenant, visible, secrets)
			if err != nil {
				continue
			}
			visible = masked
		}
		tool["tool_parameters"] = visible
	}
}

func (s *Service) ChatLog(ctx context.Context, sc domain.Scope, mode, id string) (domain.View, error) {
	data, err := s.Apps.ChatLog(ctx, sc, mode, id)
	if err != nil {
		return nil, err
	}
	s.maskClassicTools(ctx, sc, data)
	return data, nil
}

// SealClassicTools prepares both saved revisions and temporary debug forms.
// A mask is only valid for the matching tool in the current app revision.
func (s *Service) SealClassicTools(ctx context.Context, sc domain.Scope, current, next map[string]any) error {
	old := map[classicToolKey]map[string]any{}
	for _, tool := range provider.ToolObjects(current["tools"]) {
		old[classicKey(tool)], _ = tool["tool_parameters"].(map[string]any)
	}
	for _, tool := range provider.ToolObjects(next["tools"]) {
		params, _ := tool["tool_parameters"].(map[string]any)
		if len(params) == 0 {
			continue
		}
		fields, err := s.classicFields(ctx, sc, tool)
		if err != nil {
			return domain.Invalid("Agent tool parameter declarations are unavailable.")
		}
		var replace, keep []string
		for name, value := range params {
			field, ok := fields[name]
			if !ok {
				return domain.Invalid("Unknown Agent tool parameter.")
			}
			if !field.Secret || value == nil || value == "" {
				continue
			}
			input, ok := value.(string)
			if !ok {
				return domain.Invalid("Invalid Agent secret parameter.")
			}
			if classicPlaceholder(input) {
				keep = append(keep, name)
			} else {
				replace = append(replace, name)
			}
		}
		if len(keep) > 0 {
			previous := old[classicKey(tool)]
			if previous == nil {
				return provider.ErrCredentialChanged
			}
			masked, err := s.classicMasks(ctx, sc.Tenant, previous, keep)
			if err != nil {
				return err
			}
			for _, name := range keep {
				if masked[name] != params[name] {
					return provider.ErrCredentialChanged
				}
				params[name] = previous[name]
			}
		}
		if len(replace) > 0 {
			if s.Vault == nil {
				return provider.ErrCredentials
			}
			sealed, err := s.Vault.Encrypt(ctx, sc.Tenant, params, replace)
			if err != nil {
				return err
			}
			values, err := provider.ParseCredentials(sealed)
			if err != nil {
				return err
			}
			tool["tool_parameters"] = map[string]any(values)
		}
	}
	return nil
}
