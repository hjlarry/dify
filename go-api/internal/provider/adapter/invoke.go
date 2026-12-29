package adapter

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"maps"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

var _ domain.Invoker = (*Client)(nil)
var _ domain.Validator = (*Client)(nil)

func (c *Client) InvokeLLM(ctx context.Context, r domain.LLMRequest, emit func(domain.Chunk) error) error {
	if r.Name == "" || r.Type != "" && r.Type != "llm" || emit == nil {
		return domain.ErrInvalid
	}
	data := domain.Object{"model": r.Name, "model_type": "llm", "prompt_messages": r.Messages, "model_parameters": r.Parameters, "tools": r.Tools, "stop": r.Stop, "stream": r.Stream}
	call := func(send func(domain.Chunk) error) error {
		return c.stream(ctx, r.Dispatch, "llm/invoke", data, func(b json.RawMessage) error {
			var chunk domain.Chunk
			if decode(b, &chunk) != nil || chunk.Model == "" || chunk.Delta.Index == nil || chunk.Delta.Message == nil {
				return domain.ErrProtocol
			}
			return send(chunk)
		})
	}
	if r.Cost == nil {
		return call(emit)
	}
	if c.Meter == nil {
		return domain.ErrSettlement
	}
	return c.Meter.Language(ctx, r.Model, call, emit)
}

func (c *Client) Validate(ctx context.Context, m domain.Model) (domain.Credentials, error) {
	route := "model/validate_provider_credentials"
	data := domain.Object{}
	if m.Name != "" || m.Type != "" {
		if m.Name == "" || m.Type == "" {
			return nil, domain.ErrInvalid
		}
		route = "model/validate_model_credentials"
		data["model"], data["model_type"] = m.Name, m.Type
	}
	var out struct {
		Result      *bool              `json:"result"`
		Credentials domain.Credentials `json:"credentials"`
	}
	if err := c.first(ctx, m.Dispatch, route, data, &out); err != nil {
		return nil, err
	}
	if out.Result == nil {
		return nil, domain.ErrProtocol
	}
	if !*out.Result {
		return nil, domain.ErrValidation
	}
	credentials := domain.Credentials{}
	maps.Copy(credentials, m.Credentials)
	maps.Copy(credentials, out.Credentials)
	return credentials, nil
}

func (c *Client) Schema(ctx context.Context, m domain.Model) (domain.Object, error) {
	var out struct {
		Schema domain.Object `json:"model_schema"`
	}
	if err := c.first(ctx, m.Dispatch, "model/schema", domain.Object{"model": m.Name, "model_type": m.Type}, &out); err != nil {
		return nil, err
	}
	if out.Schema == nil {
		return nil, domain.ErrProtocol
	}
	return out.Schema, nil
}

func (c *Client) Embed(ctx context.Context, m domain.Model, texts []string, inputType string) (domain.Object, error) {
	var out domain.Object
	err := c.modelResult(ctx, m, "text_embedding/invoke", domain.Object{"model_type": "text-embedding", "model": m.Name, "texts": texts, "input_type": inputType}, &out)
	return out, err
}

func (c *Client) EmbedFiles(ctx context.Context, m domain.Model, documents []domain.Object, inputType string) (domain.Object, error) {
	var out domain.Object
	err := c.modelResult(ctx, m, "multimodal_embedding/invoke", domain.Object{"model_type": "text-embedding", "model": m.Name, "documents": documents, "input_type": inputType}, &out)
	return out, err
}

func (c *Client) Rerank(ctx context.Context, m domain.Model, query string, docs []string, threshold *float64, topN *int) (domain.Object, error) {
	var out domain.Object
	err := c.modelResult(ctx, m, "rerank/invoke", domain.Object{"model_type": "rerank", "model": m.Name, "query": query, "docs": docs, "score_threshold": threshold, "top_n": topN}, &out)
	return out, err
}

func (c *Client) RerankFiles(ctx context.Context, m domain.Model, query domain.Object, docs []domain.Object, threshold *float64, topN *int) (domain.Object, error) {
	var out domain.Object
	err := c.modelResult(ctx, m, "multimodal_rerank/invoke", domain.Object{"model_type": "rerank", "model": m.Name, "query": query, "docs": docs, "score_threshold": threshold, "top_n": topN}, &out)
	return out, err
}

func (c *Client) Trigger(ctx context.Context, r domain.TriggerRequest) (domain.Object, error) {
	if len(r.RawHTTP) == 0 || r.Subscription == nil {
		return nil, domain.ErrInvalid
	}
	route := "trigger/dispatch_event"
	data := domain.Object{"credential_type": r.CredentialType, "subscription": r.Subscription, "raw_http_request": hex.EncodeToString(r.RawHTTP)}
	d := r.Dispatch
	d.App = ""
	if r.Event != "" {
		route = "trigger/invoke_event"
		data["event"], data["parameters"], data["payload"] = r.Event, r.Parameters, r.Payload
	} else {
		d.User = ""
	}
	var out domain.Object
	if err := c.first(ctx, d, route, data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type partialFile struct {
	size  int
	bytes []byte
}

func (c *Client) InvokeTool(ctx context.Context, r domain.ToolRequest, emit func(domain.ToolMessage) error) error {
	if r.Tool == "" || emit == nil {
		return domain.ErrInvalid
	}
	data := domain.Object{"tool": r.Tool, "credential_type": r.CredentialType, "tool_parameters": r.Parameters}
	return c.messages(ctx, r.Dispatch, "tool/invoke", pluginPayload(r.Dispatch, "tool/invoke", data), emit)
}

func (c *Client) messages(ctx context.Context, d domain.Dispatch, route string, body payload, emit func(domain.ToolMessage) error) error {
	files := map[string]*partialFile{}
	buffered := 0
	const maxFile = 30 << 20
	err := c.dispatch(ctx, d, route, body, func(raw json.RawMessage) error {
		var m domain.ToolMessage
		if decode(raw, &m) != nil || m.Type == "" {
			return domain.ErrProtocol
		}
		if m.Type != "blob_chunk" {
			return emit(m)
		}
		var part struct {
			Message struct {
				ID    string `json:"id"`
				Total int    `json:"total_length"`
				Blob  []byte `json:"blob"`
				End   bool   `json:"end"`
			} `json:"message"`
		}
		if decode(raw, &part) != nil {
			return domain.ErrProtocol
		}
		p := part.Message
		if p.ID == "" || len(p.ID) > 256 || len(p.Blob) > 8192 || p.Total < 0 || p.Total > maxFile || buffered+len(p.Blob) > maxFile {
			return domain.ErrProtocol
		}
		f := files[p.ID]
		if f == nil {
			if len(files) >= 128 {
				return domain.ErrProtocol
			}
			f = &partialFile{size: p.Total}
			files[p.ID] = f
		}
		if f.size != p.Total || len(f.bytes)+len(p.Blob) > maxFile {
			return domain.ErrProtocol
		}
		f.bytes = append(f.bytes, p.Blob...)
		buffered += len(p.Blob)
		if !p.End {
			return nil
		}
		if len(f.bytes) != p.Total {
			return domain.ErrProtocol
		}
		delete(files, p.ID)
		buffered -= len(f.bytes)
		return emit(domain.ToolMessage{Type: "blob", Message: domain.Object{"blob": f.bytes}, Meta: m.Meta})
	})
	if err == nil && len(files) > 0 {
		return domain.ErrProtocol
	}
	return err
}

func (c *Client) EmbeddingTokens(ctx context.Context, m domain.Model, texts []string) ([]int, error) {
	if m.Name == "" || m.Type != "text-embedding" {
		return nil, domain.ErrInvalid
	}
	if len(texts) == 0 {
		return []int{}, nil
	}
	var out struct {
		Tokens []*int `json:"num_tokens"`
	}
	err := c.first(ctx, m.Dispatch, "text_embedding/num_tokens", domain.Object{"model_type": m.Type, "model": m.Name, "texts": texts}, &out)
	if err != nil {
		return nil, err
	}
	if len(out.Tokens) != len(texts) {
		return nil, domain.ErrProtocol
	}
	counts := make([]int, len(texts))
	for i, n := range out.Tokens {
		if n == nil || *n < 0 || *n > 1<<31-1 {
			return nil, domain.ErrProtocol
		}
		counts[i] = *n
	}
	return counts, nil
}

func (c *Client) modelResult(ctx context.Context, m domain.Model, route string, data domain.Object, out *domain.Object) error {
	return c.meteredCall(ctx, m, func() error { return c.first(ctx, m.Dispatch, route, data, out) })
}

func (c *Client) meteredCall(ctx context.Context, m domain.Model, call func() error) error {
	if m.Cost == nil {
		return call()
	}
	if c.Meter == nil {
		return domain.ErrSettlement
	}
	return c.Meter.Unary(ctx, m, call)
}

// LLMTokens uses the same installation, model and credentials as invocation.
// Counting a prompt is not a model generation and does not debit a quota.
func (c *Client) LLMTokens(ctx context.Context, m domain.Model, messages, tools []domain.Object) (int, error) {
	if m.Name == "" || m.Type != "llm" {
		return 0, domain.ErrInvalid
	}
	if messages == nil {
		messages = []domain.Object{}
	}
	var out struct {
		Count *int `json:"num_tokens"`
	}
	err := c.first(ctx, m.Dispatch, "llm/num_tokens", domain.Object{"model_type": m.Type, "model": m.Name, "prompt_messages": messages, "tools": tools}, &out)
	if err != nil {
		return 0, err
	}
	if out.Count == nil || *out.Count < 0 || *out.Count > 1<<31-1 {
		return 0, domain.ErrProtocol
	}
	return *out.Count, nil
}
func (c *Client) Moderate(ctx context.Context, m domain.Model, text string) (bool, error) {
	if m.Type != "moderation" || m.Name == "" || m.Cost != nil {
		return false, domain.ErrInvalid
	}
	var reply struct {
		Result *bool `json:"result"`
	}
	err := c.first(ctx, m.Dispatch, "moderation/invoke", domain.Object{"model_type": m.Type, "model": m.Name, "text": text}, &reply)
	if err != nil {
		return false, err
	}
	if reply.Result == nil {
		return false, domain.ErrProtocol
	}
	return *reply.Result, nil
}
