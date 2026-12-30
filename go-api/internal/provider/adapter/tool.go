package adapter

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *Client) ToolProvider(ctx context.Context, tenant string, id domain.ID) (domain.ToolProvider, error) {
	var out domain.ToolProvider
	if err := id.Check(""); err != nil {
		return out, err
	}
	var row declarationRow
	err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/tool", query: url.Values{"provider": {id.Name}, "plugin_id": {id.Plugin}}}, &row)
	if err != nil {
		return out, err
	}
	out, err = row.provider(tenant)
	if err != nil || out.ID != id {
		return domain.ToolProvider{}, domain.ErrProtocol
	}
	identity, _ := row.Declaration["identity"].(domain.Object)
	identity["name"] = id.String()
	tools, _ := row.Declaration["tools"].([]any)
	for _, v := range tools {
		tool, _ := v.(domain.Object)
		meta, ok := tool["identity"].(domain.Object)
		if !ok {
			return domain.ToolProvider{}, domain.ErrProtocol
		}
		meta["provider"] = id.String()
	}
	return out, nil
}

func (c *Client) ValidateTool(ctx context.Context, d domain.Dispatch) error {
	return c.validateProvider(ctx, d, "tool/validate_credentials")
}

func (c *Client) ValidateTrigger(ctx context.Context, d domain.Dispatch) error {
	return c.validateProvider(ctx, d, "trigger/validate_credentials")
}

func (c *Client) validateProvider(ctx context.Context, d domain.Dispatch, path string) error {
	var reply struct {
		Result *bool `json:"result"`
	}
	if err := c.first(ctx, d, path, domain.Object{}, &reply); err != nil {
		return err
	}
	if reply.Result == nil {
		return domain.ErrProtocol
	}
	if !*reply.Result {
		return domain.ErrValidation
	}
	return nil
}

// ToolParameters asks the same provider version and credential resolved for
// invocation. Dynamic parameters override the static declarations by name.
func (c *Client) ToolParameters(ctx context.Context, r domain.ToolRequest) ([]domain.Object, error) {
	var out struct{ Parameters []domain.Object }
	if err := c.first(ctx, r.Dispatch, "tool/get_runtime_parameters", domain.Object{"tool": r.Tool}, &out); err != nil {
		return nil, err
	}
	if out.Parameters == nil {
		return nil, domain.ErrProtocol
	}
	return out.Parameters, nil
}

// ToolProviders matches the Console's first-page management/tools listing.
// Installation reconciliation uses its own complete inventory.
func (c *Client) ToolProviders(ctx context.Context, tenant string) ([]domain.ToolProvider, error) {
	var rows []declarationRow
	if err := c.unary(ctx, request{method: "GET", tenant: tenant, path: "management/tools", query: url.Values{"page": {"1"}, "page_size": {"256"}}}, &rows); err != nil {
		return nil, err
	}
	out := make([]domain.ToolProvider, 0, len(rows))
	seen := map[domain.ID]bool{}
	for _, r := range rows {
		p, err := r.catalog(tenant, "tools")
		if err != nil || seen[p.ID] {
			return nil, domain.ErrProtocol
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out, nil
}

// CheckTool never interprets a legacy false result or transport failure as
// proof that a credential is invalid. Only expose known, non-secret reasons.
func (c *Client) CheckTool(ctx context.Context, d domain.Dispatch) (domain.CredentialCheck, error) {
	var check domain.CredentialCheck
	kind := d.CredentialType
	switch kind {
	case "api-key":
		kind = "api_key"
	case "oauth2":
	default:
		return check, domain.ErrCredentials
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var reply domain.Object
	err := c.first(ctx, d, "tool/validate_credentials", domain.Object{"credential_type": kind, "result_format": "detailed"}, &reply)
	if err != nil {
		var plugin *domain.PluginError
		if errors.As(err, &plugin) && plugin.Kind == "NotImplementedError" {
			return domain.CredentialCheck{Status: "unsupported"}, nil
		}
		return check, err
	}
	if len(reply) == 1 && reply["result"] == true {
		return domain.CredentialCheck{Status: "valid"}, nil
	}
	return credentialResult(reply, "valid", "invalid", "temporarily_unavailable", "unsupported")
}

func credentialResult(reply domain.Object, allowed ...string) (domain.CredentialCheck, error) {
	var check domain.CredentialCheck
	status, _ := reply["status"].(string)
	retryable, ok := reply["retryable"].(bool)
	reason, present := reply["reason_code"]
	if len(reply) != 3 || !ok || !present {
		return check, domain.ErrProtocol
	}
	if !slices.Contains(allowed, status) {
		return check, domain.ErrProtocol
	}
	switch reason {
	case nil:
	case "credential_invalid", "credential_expired", "credential_revoked", "provider_timeout", "provider_network_error", "provider_rate_limited", "provider_unavailable":
		code := reason.(string)
		check.Reason = &code
	default:
		return check, domain.ErrProtocol
	}
	check.Status, check.Retryable = status, retryable
	return check, nil
}
