package adapter

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type mcpDeclaration struct {
	Name, Description string
	InputSchema       struct {
		Type       string
		Required   []string
		Properties map[string]engine.Fields
	}
	OutputSchema engine.Fields
}

func mcpParameters(stored, name string) (nodes.ToolBinding, bool, error) {
	var binding nodes.ToolBinding
	var declarations []mcpDeclaration
	if name == "" || json.Unmarshal([]byte(stored), &declarations) != nil {
		return binding, false, provider.ErrInvalid
	}
	var found *mcpDeclaration
	for i, d := range declarations {
		if name == d.Name {
			if found != nil || d.InputSchema.Type != "object" {
				return binding, false, provider.ErrInvalid
			}
			found = &declarations[i]
		}
	}
	if found == nil {
		return binding, false, provider.ErrMissing
	}
	params := map[string]nodes.ToolParameter{}
	var inputs []any
	for _, k := range slices.Sorted(maps.Keys(found.InputSchema.Properties)) {
		prop := found.InputSchema.Properties[k]
		types := provider.MCPInputTypes(prop)
		kind := "string"
		if len(types) == 1 {
			kind = types[0]
		}
		// A union must retain the runtime type (e.g. string OR string[]).
		if len(types) > 1 {
			kind = ""
		}
		params[k] = nodes.ToolParameter{Type: kind, Required: slices.Contains(found.InputSchema.Required, k)}
		inputs = append(inputs, engine.Fields{"name": k, "type": kind, "required": params[k].Required, "form": "llm", "input_schema": prop, "llm_description": prop["description"]})
	}
	binding.Parameters = params
	binding.Declaration = engine.Fields{"description": engine.Fields{"llm": found.Description}, "parameters": inputs, "output_schema": found.OutputSchema}
	return binding, len(found.OutputSchema) > 0, nil
}

func (t ToolProviders) mcpSecrets(ctx context.Context, raw string) (provider.Credentials, error) {
	data, err := provider.ParseCredentials(raw)
	if err != nil {
		return nil, err
	}
	var keys []string
	for k, v := range data {
		if s, ok := v.(string); ok && s != "" {
			keys = append(keys, k)
		}
	}
	return t.Vault.Decrypt(ctx, t.Builtin.Owner.Tenant, raw, keys)
}

func (t ToolProviders) mcpTarget(ctx context.Context, row provider.MCPTool, preferOAuth bool) (*url.URL, http.Header, error) {
	// The URL is stored as one encrypted string. Credentials and headers
	// encrypt individual top-level strings, leaving nested OAuth metadata intact.
	b, _ := json.Marshal(map[string]string{"url": row.URL})
	clear, err := t.mcpSecrets(ctx, string(b))
	if err != nil {
		return nil, nil, err
	}
	address, _ := clear["url"].(string)
	dest, err := url.Parse(address)
	if err != nil || dest.Hostname() == "" || dest.User != nil || dest.Scheme != "https" && dest.Scheme != "http" {
		return nil, nil, provider.ErrInvalid
	}
	values, err := t.mcpSecrets(ctx, row.Headers)
	if err != nil {
		return nil, nil, err
	}
	h := http.Header{}
	for k, v := range values {
		str, ok := v.(string)
		if !ok || !validHeader(k, str) || h.Get(k) != "" {
			return nil, nil, provider.ErrCredentials
		}
		switch strings.ToLower(k) {
		case "mcp-session-id", "mcp-protocol-version", "x-dify-sso-token":
			return nil, nil, provider.ErrCredentials
		}
		h.Set(k, str)
	}
	if len(h) == 0 || preferOAuth {
		credentials, err := t.mcpSecrets(ctx, row.Credentials)
		if err != nil {
			return nil, nil, err
		}
		if token, ok := credentials["access_token"].(string); ok && token != "" {
			kind, _ := credentials["token_type"].(string)
			if kind == "" {
				kind = "Bearer"
			}
			v := strings.ToUpper(kind[:1]) + strings.ToLower(kind[1:]) + " " + token
			if !validHeader("Authorization", v) {
				return nil, nil, provider.ErrCredentials
			}
			h.Set("Authorization", v)
		}
	}
	if row.Mode != "" && row.Mode != "off" {
		if row.Mode != "idp_token" || t.MCPIdentity == nil {
			return nil, nil, provider.ErrCredentials
		}
		value, err := t.MCPIdentity(ctx, t.Builtin.Owner, address)
		if err != nil || value == "" || !validHeader("X-Dify-SSO-Token", value) {
			return nil, nil, provider.ErrCredentials
		}
		h.Set("X-Dify-SSO-Token", value)
	}
	return dest, h, nil
}

func (t ToolProviders) mcpBinding(ctx context.Context, spec nodes.ToolSpec) (nodes.ToolBinding, error) {
	var binding nodes.ToolBinding
	row, err := t.Store.MCPTool(ctx, t.Builtin.Owner.Tenant, spec.ID)
	if err != nil {
		return binding, err
	}
	if !row.Authed {
		return binding, provider.ErrCredentials
	}
	binding, structured, err := mcpParameters(row.Tools, spec.Name)
	if err != nil {
		return binding, err
	}
	endpoint, headers, err := t.mcpTarget(ctx, row, false)
	if err != nil {
		return binding, err
	}
	binding.Invoke = func(ctx context.Context, args engine.Fields, emit func(provider.ToolMessage) error) (engine.Usage, error) {
		client := mcpClient(row)
		defer client.CloseIdleConnections()
		reply, err := t.callMCP(ctx, client, row, endpoint, headers, spec.Name, args)
		if err != nil {
			return engine.Usage{}, err
		}
		usage := mcpUsage(reply["_meta"], 0)
		err = emitMCP(reply, structured, emit)
		if err != nil && ctx.Err() == nil {
			return usage, &engine.NodeError{Type: "ToolInvokeError", Message: "Invalid MCP tool result", Uncertain: true}
		}
		return usage, err
	}
	return binding, nil
}

func mcpUsage(raw any, depth int) engine.Usage {
	if depth > 16 {
		return engine.Usage{}
	}
	switch obj := raw.(type) {
	case engine.Fields:
		if obj["usage"] != nil {
			return mcpUsage(obj["usage"], depth+1)
		}
		if obj["prompt_tokens"] != nil || obj["total_tokens"] != nil || obj["completion_tokens"] != nil {
			var usage engine.Usage
			b, _ := json.Marshal(obj)
			if json.Unmarshal(b, &usage) == nil && usage.Prompt >= 0 && usage.Completion >= 0 && usage.Total >= 0 {
				return usage
			}
			return engine.Usage{}
		}
		for _, k := range slices.Sorted(maps.Keys(obj)) {
			if u := mcpUsage(obj[k], depth+1); u != (engine.Usage{}) {
				return u
			}
		}
	case []any:
		for _, item := range obj {
			if u := mcpUsage(item, depth+1); u != (engine.Usage{}) {
				return u
			}
		}
	}
	return engine.Usage{}
}

func mcpClient(row provider.MCPTool) *http.Client {
	timeout := func(sec, def float64) time.Duration {
		if !(sec > 0 && sec <= 3600) {
			sec = def
		}
		return time.Duration(sec * float64(time.Second))
	}
	connect, read := timeout(row.Timeout, 30), timeout(row.ReadTimeout, 300)
	client := outbound.NewRequestClient(outbound.Timeouts{Total: connect + read, Connect: connect, Read: read, Write: connect})
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client
}

// manageMCP uses workspace authorization only. The identity of a future
// workflow caller is unavailable during catalog discovery.
func (t ToolProviders) manageMCP(ctx context.Context, tenant string, row provider.MCPTool, check bool) ([]provider.Object, error) {
	t.Builtin.Owner.Tenant = tenant
	row.Mode = "off"
	endpoint, headers, err := t.mcpTarget(ctx, row, !check)
	if err != nil {
		return nil, err
	}
	client := mcpClient(row)
	defer client.CloseIdleConnections()
	session := mcpSession{client: client, endpoint: endpoint, headers: headers}
	var result []provider.Object
	if check {
		_, err = session.connected(ctx, func() (engine.Fields, error) { return nil, nil })
	} else {
		result, err = session.list(ctx)
	}
	if err != nil && session.authRequired {
		return nil, &provider.MCPChallenge{Authenticate: session.authChallenge}
	}
	return result, err
}

func (t ToolProviders) DiscoverMCP(ctx context.Context, tenant string, row provider.MCPTool) ([]provider.Object, error) {
	return t.manageMCP(ctx, tenant, row, false)
}

func (t ToolProviders) CheckMCP(ctx context.Context, tenant string, row provider.MCPTool) error {
	_, err := t.manageMCP(ctx, tenant, row, true)
	return err
}

// A fresh session is safe after an explicit HTTP authorization rejection.
// Never replay a tool after a timeout, ambiguous response or protocol error.
func (t ToolProviders) callMCP(ctx context.Context, client *http.Client, row provider.MCPTool, endpoint *url.URL, headers http.Header, name string, args engine.Fields) (engine.Fields, error) {
	session := mcpSession{client: client, endpoint: endpoint, headers: headers.Clone()}
	reply, err := session.call(ctx, name, args)
	if err == nil || ctx.Err() != nil || !session.authRequired || t.RenewMCP == nil || row.Mode == "idp_token" {
		return reply, err
	}
	fresh, e := t.RenewMCP(ctx, t.Builtin.Owner.Tenant, row, session.authChallenge)
	if e != nil {
		return nil, provider.ErrCredentials
	}
	target, auth, e := t.mcpTarget(ctx, fresh, true)
	if e != nil || target.String() != endpoint.String() {
		return nil, provider.ErrCredentials
	}
	retry := mcpSession{client: client, endpoint: target, headers: auth}
	return retry.call(ctx, name, args)
}
