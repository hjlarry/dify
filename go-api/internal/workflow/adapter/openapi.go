package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// The 1.21.1 controller stores parsed operations in tool_api_providers.tools_str.
// Do not re-fetch an imported schema, resolve remote references, or substitute
// a host provided in node parameters.
type apiOperation struct {
	Description string
	URL         string `json:"server_url"`
	Method      string
	Name        string `json:"operation_id"`
	Parameters  []struct {
		Name        string
		Description string `json:"llm_description"`
		Form        string
		Schema      engine.Fields `json:"input_schema"`
		nodes.ToolParameter
	}
	OpenAPI struct {
		Parameters []struct {
			Name, In string
			Required bool
			Schema   engine.Fields
		}
		RequestBody struct{ Content json.RawMessage }
		Components  struct{ Schemas map[string]apiSchema }
	}
}

type apiSchema struct {
	Ref        string `json:"$ref"`
	Required   []string
	Properties map[string]engine.Fields
}
type apiCall struct {
	op    apiOperation
	auth  provider.Credentials
	files nodes.FileLoader
}

func apiBinding(stored, name string, auth provider.Credentials, files nodes.FileLoader) (nodes.ToolBinding, error) {
	var binding nodes.ToolBinding
	var operations []apiOperation
	d := json.NewDecoder(strings.NewReader(stored))
	d.UseNumber()
	if !json.Valid([]byte(stored)) || d.Decode(&operations) != nil {
		return binding, provider.ErrInvalid
	}
	for _, op := range operations {
		if op.Name == "" {
			op.Name = "default_tool"
		}
		if op.Name != name {
			continue
		}
		op.Method = strings.ToUpper(op.Method)
		switch op.Method {
		case "GET", "POST", "HEAD", "PUT", "PATCH", "DELETE":
		default:
			return binding, provider.ErrInvalid
		}
		if binding.Invoke != nil {
			return nodes.ToolBinding{}, provider.ErrInvalid
		}
		var parameters []any
		fields := map[string]nodes.ToolParameter{}
		for _, p := range op.Parameters {
			if p.Name == "" {
				return nodes.ToolBinding{}, provider.ErrInvalid
			}
			fields[p.Name] = p.ToolParameter
			form := p.Form
			if form == "" {
				form = "llm"
			}
			parameters = append(parameters, engine.Fields{"name": p.Name, "type": p.Type, "form": form, "required": p.Required, "llm_description": p.Description, "input_schema": p.Schema})
		}
		if len(fields) > 0 {
			binding.Parameters = fields
		}
		binding.Declaration = engine.Fields{"description": engine.Fields{"llm": op.Description}, "parameters": parameters}
		call := apiCall{op, auth, files}
		binding.Invoke = func(ctx context.Context, params engine.Fields, emit func(provider.ToolMessage) error) (engine.Usage, error) {
			client := apiToolClient()
			defer client.CloseIdleConnections()
			return engine.Usage{}, call.invoke(ctx, client, params, emit)
		}
	}
	if binding.Invoke == nil {
		return binding, provider.ErrMissing
	}
	return binding, nil
}

func (c apiCall) invoke(ctx context.Context, client *http.Client, args engine.Fields, emit func(provider.ToolMessage) error) error {
	req, err := c.request(ctx, args)
	if err != nil {
		return err
	}
	changed := req.Method != "GET" && req.Method != "HEAD"
	res, err := client.Do(req)
	if err != nil {
		return toolRequestError(ctx, err, changed)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 400 {
		return toolStatusError(res.StatusCode)
	}
	const maxSize = 16 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, maxSize+1))
	if err != nil || len(b) > maxSize {
		return &engine.NodeError{Type: "ToolInvokeError", Message: "Invalid tool response", Uncertain: changed}
	}
	text := strings.ToValidUTF8(string(b), "�")
	if len(b) == 0 {
		text = "Empty response from the tool, please check your parameters and try again."
	} else if strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "application/json") && json.Valid(b) {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var obj engine.Fields
		if d.Decode(&obj) == nil && obj != nil {
			if err := emit(provider.ToolMessage{Type: "json", Message: engine.Fields{"json_object": obj}}); err != nil {
				return err
			}
		}
	}
	return emit(provider.ToolMessage{Type: "text", Message: engine.Fields{"text": text}})
}

func (c apiCall) request(ctx context.Context, args engine.Fields) (*http.Request, error) {
	base, err := url.Parse(c.op.URL)
	if err != nil || base.Hostname() == "" || base.User != nil || base.Scheme != "https" && base.Scheme != "http" || base.Fragment != "" {
		return nil, provider.ErrInvalid
	}
	h := http.Header{}
	params := base.Query()
	target := c.op.URL
	var cookies []*http.Cookie
	for _, p := range c.op.OpenAPI.Parameters {
		value, ok := args[p.Name]
		if !ok {
			if p.Required {
				return nil, missingArgument(p.Name)
			}
			value = p.Schema["default"]
			if value == nil {
				value = ""
			}
		}
		switch p.In {
		case "path":
			escaped := strings.ReplaceAll(url.QueryEscape(apiString(value)), "+", "%20")
			target = strings.ReplaceAll(target, "{"+p.Name+"}", escaped)
		case "query":
			if value != "" {
				params.Del(p.Name)
				addFormValue(params, p.Name, value)
			}
		case "cookie":
			item := &http.Cookie{Name: p.Name, Value: apiString(value)}
			if item.Valid() != nil {
				return nil, provider.ErrInvalid
			}
			cookies = append(cookies, item)
		case "header":
			if !validHeader(p.Name, apiString(value)) {
				return nil, provider.ErrInvalid
			}
			h.Set(p.Name, apiString(value))
		}
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || strings.ContainsAny(target, "{}") {
		return nil, provider.ErrInvalid
	}
	if err := c.authorize(h, params); err != nil {
		return nil, err
	}
	u.RawQuery = params.Encode()
	body, media, err := c.body(ctx, args)
	if err != nil {
		return nil, err
	}
	if media != "" {
		h.Set("Content-Type", media)
	}
	req, err := http.NewRequestWithContext(ctx, c.op.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, provider.ErrInvalid
	}
	req.Header = h
	for _, item := range cookies {
		req.AddCookie(item)
	}
	return req, nil
}

func apiString(v any) string {
	value, err := engine.NewValue(v)
	if err != nil {
		return ""
	}
	return value.Diagnostic()
}
func addFormValue(target url.Values, name string, value any) {
	if items, ok := value.([]any); ok {
		for _, item := range items {
			target.Add(name, apiString(item))
		}
		return
	}
	target.Add(name, apiString(value))
}
func validHeader(k, v string) bool {
	switch strings.ToLower(k) {
	case "", "host", "content-length", "connection", "transfer-encoding", "upgrade", "proxy-authorization":
		return false
	}
	return !strings.ContainsAny(k, " \t:\r\n\x00") && !strings.ContainsAny(v, "\r\n\x00")
}
func (c apiCall) authorize(h http.Header, q url.Values) error {
	token, ok := c.auth["api_key_value"].(string)
	switch c.auth["auth_type"] {
	case "none":
		return nil
	case "api_key", "api_key_header":
		if !ok {
			return provider.ErrCredentials
		}
		header, _ := c.auth["api_key_header"].(string)
		if header == "" {
			header = "Authorization"
		}
		if token != "" {
			switch c.auth["api_key_header_prefix"] {
			case "basic":
				token = "Basic " + token
			case "bearer":
				token = "Bearer " + token
			}
		}
		if !validHeader(header, token) {
			return provider.ErrCredentials
		}
		h.Set(header, token)
	case "api_key_query":
		if !ok {
			return provider.ErrCredentials
		}
		name, _ := c.auth["api_key_query_param"].(string)
		if name == "" {
			name = "key"
		}
		q.Set(name, token)
	default:
		return provider.ErrCredentials
	}
	return nil
}
func missingArgument(name string) error {
	return &engine.NodeError{Type: "ToolParameterError", Message: fmt.Sprintf("Missing required parameter %s", name)}
}

func (c apiCall) bodySchema() (string, apiSchema, error) {
	var content struct{ Schema apiSchema }
	raw := c.op.OpenAPI.RequestBody.Content
	if len(raw) == 0 || string(raw) == "null" {
		return "", content.Schema, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return "", content.Schema, provider.ErrInvalid
	}
	if !d.More() {
		return "", content.Schema, nil
	}
	key, err := d.Token()
	if err != nil || d.Decode(&content) != nil {
		return "", content.Schema, provider.ErrInvalid
	}
	media, _, err := mime.ParseMediaType(key.(string))
	if err != nil {
		return "", content.Schema, provider.ErrInvalid
	}
	schema := content.Schema
	if schema.Ref != "" {
		name, local := strings.CutPrefix(schema.Ref, "#/components/schemas/")
		resolved, found := c.op.OpenAPI.Components.Schemas[name]
		if !local || !found || resolved.Ref != "" {
			return "", content.Schema, provider.ErrInvalid
		}
		schema = resolved
	}
	return media, schema, nil
}

// PreviewAPI reuses the workflow encoder, outbound checks and response limits.
// Preview has no run owner, so it cannot load stored workflow files.
func PreviewAPI(ctx context.Context, operations, tool string, creds provider.Credentials, parameters provider.Object) (string, error) {
	binding, err := apiBinding(operations, tool, creds, nil)
	if err != nil {
		return "", err
	}
	var text string
	_, err = binding.Invoke(ctx, parameters, func(message provider.ToolMessage) error {
		if message.Type == "text" {
			text, _ = message.Message["text"].(string)
		}
		return nil
	})
	return text, err
}
