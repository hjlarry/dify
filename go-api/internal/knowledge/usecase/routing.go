package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) routingRequest(ctx context.Context, c domain.Caller, model *domain.Model) (provider.LLMRequest, domain.Object, error) {
	var req provider.LLMRequest
	if model == nil || model.Name == "" || model.Provider == "" || s.Generator == nil {
		return req, nil, domain.Invalid("A routing model is required.")
	}
	a := domain.Scope{Tenant: c.Tenant}
	if c.Role == "account" {
		a.Account = c.User
	}
	m, err := s.model(ctx, a, "llm", model.Provider, model.Name)
	if err != nil {
		return req, nil, err
	}
	m.User, m.App = c.User, c.App
	schema, err := s.Generator.Schema(ctx, m)
	if err != nil {
		return req, nil, err
	}
	if len(schema) == 0 {
		return req, nil, domain.ErrRetrieval
	}
	req = provider.LLMRequest{Model: m, Parameters: domain.Object{}, Stream: true}
	maps.Copy(req.Parameters, model.Parameters)
	switch raw := req.Parameters["stop"].(type) {
	case []string:
		req.Stop = slices.Clone(raw)
	case string:
		req.Stop = []string{raw}
	case []any:
		for _, v := range raw {
			req.Stop = append(req.Stop, fmt.Sprint(v))
		}
	}
	delete(req.Parameters, "stop")
	return req, schema, nil
}

func (s *Service) routingResponse(ctx context.Context, req provider.LLMRequest) (domain.Object, domain.Object, error) {
	var b strings.Builder
	var usage domain.Object
	var call string
	err := s.Generator.InvokeLLM(ctx, req, func(chunk provider.Chunk) error {
		if u := chunk.Delta.Usage; u != nil {
			usage = u
		}
		if calls, ok := chunk.Delta.Message["tool_calls"].([]any); ok && len(calls) > 0 && call == "" {
			call = domain.Text(domain.Child(domain.Child(calls[0])["function"])["name"])
		}
		text := chunk.Text()
		if b.Len()+len(text) > 1<<20 {
			return domain.ErrRetrieval
		}
		b.WriteString(text)
		return nil
	})
	if err != nil {
		var failure *provider.PluginError
		if ctx.Err() != nil {
			return nil, usage, ctx.Err()
		}
		if errors.As(err, &failure) && strings.Contains(strings.ToLower(failure.Kind), "moderation") {
			return nil, usage, err
		}
		// The reference treats a failed selection as no match. Never discard
		// metered usage that was emitted before an ordinary routing failure.
		return nil, usage, nil
	}
	if !req.Stream {
		return domain.Object{"action": call}, usage, nil
	}
	text := strings.TrimSpace(b.String())
	if _, rest, ok := strings.Cut(text, "```"); ok {
		text, _, _ = strings.Cut(rest, "```")
	}
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	var result domain.Object
	if start >= 0 && end > start {
		dec := json.NewDecoder(strings.NewReader(text[start : end+1]))
		dec.UseNumber()
		if dec.Decode(&result) != nil {
			return nil, usage, nil
		}
	}
	return result, usage, nil
}

func (s *Service) selectIndex(ctx context.Context, r domain.Search, indices []domain.Index) ([]domain.Index, domain.Object, error) {
	req, schema, err := s.routingRequest(ctx, r.Caller, r.Model)
	if err != nil || len(indices) == 1 {
		return indices, nil, err
	}
	features, _ := json.Marshal(schema["features"])
	var names []string
	_ = json.Unmarshal(features, &names)
	tools := slices.Contains(names, "tool-call") || slices.Contains(names, "multi-tool-call")
	var offered, ids []string
	for _, k := range indices {
		desc := k.Description
		if desc == "" {
			desc = "useful for when you want to answer queries about the " + k.Name
		}
		desc = strings.NewReplacer("\r", "", "\n", "").Replace(desc)
		if tools {
			req.Tools = append(req.Tools, domain.Object{"name": k.Dataset, "description": desc, "parameters": domain.Object{"type": "object", "properties": domain.Object{}, "required": []string{}}})
		} else {
			tool := k.Dataset + ": " + desc
			id := k.Dataset
			if r.Model.Mode != "completion" {
				tool += ", args: {'query': {'title': 'Query', 'description': 'Query for the dataset to be used to retrieve the dataset.', 'type': 'string'}}"
				id = strconv.Quote(id)
			}
			offered = append(offered, tool)
			ids = append(ids, id)
		}
	}
	if tools {
		req.Stream = false
		req.Stop = nil
		req.Parameters = domain.Object{"temperature": 0.2, "top_p": 0.3, "max_tokens": 1500}
		req.Messages = []domain.Object{{"role": "system", "content": "You are a helpful AI assistant."}, {"role": "user", "content": r.Query}}
	} else {
		instructions := strings.ReplaceAll(retrievalFormatInstructions, "{tools}", strings.Join(ids, ", "))
		system := strings.Join([]string{retrievalPrefix, strings.Join(offered, "\n"), instructions, retrievalSuffix}, "\n\n")
		req.Messages = []domain.Object{{"role": "system", "content": system}, {"role": "user", "content": r.Query}}
		if r.Model.Mode == "completion" {
			req.Messages = []domain.Object{{"role": "user", "content": strings.TrimSuffix(system, "Thought:") + "Question: " + r.Query + "\nThought: "}}
		}
		req.Stop = []string{"Observation:"}
	}
	result, usage, err := s.routingResponse(ctx, req)
	id := domain.Text(result["action"])
	for _, k := range indices {
		if k.Dataset == id {
			return []domain.Index{k}, usage, err
		}
	}
	return nil, usage, err
}

func (s *Service) automaticFilter(ctx context.Context, r domain.Search, indices []domain.Index) (*domain.Filter, domain.Object, error) {
	model := r.MetadataModel
	if model == nil || model.Mode != "chat" && model.Mode != "completion" {
		return nil, nil, domain.Invalid("metadata_model_config is required for this method")
	}
	fields := []string{}
	for _, k := range indices {
		data, err := s.Store.Metadata(ctx, domain.Scope{Tenant: k.Tenant, Dataset: k.Dataset})
		if err != nil {
			return nil, nil, err
		}
		rows, _ := data["doc_metadata"].([]domain.Object)
		for _, row := range rows {
			fields = append(fields, domain.Text(row["name"]))
		}
	}
	req, _, err := s.routingRequest(ctx, r.Caller, model)
	if err != nil {
		return nil, nil, err
	}
	data, _ := json.Marshal(fields)
	format := strings.NewReplacer("{fields}", string(data), "{query}", r.Query)
	if model.Mode == "completion" {
		req.Messages = []domain.Object{{"role": "user", "content": format.Replace(retrievalCompletionPrompt)}}
	} else {
		req.Messages = []domain.Object{{"role": "system", "content": retrievalSystemPrompt}, {"role": "user", "content": retrievalUserPrompt1}, {"role": "assistant", "content": retrievalAssistantPrompt1}, {"role": "user", "content": retrievalUserPrompt2}, {"role": "assistant", "content": retrievalAssistantPrompt2}, {"role": "user", "content": format.Replace(retrievalUserPrompt3)}}
	}
	result, usage, err := s.routingResponse(ctx, req)
	if err != nil {
		return nil, usage, err
	}
	filter := &domain.Filter{Logic: "or"}
	if r.Filter != nil && r.Filter.Logic != "" {
		filter.Logic = r.Filter.Logic
	}
	rows, _ := result["metadata_map"].([]any)
	for _, raw := range rows {
		row := domain.Child(raw)
		name := domain.Text(row["metadata_field_name"])
		if !slices.Contains(fields, name) {
			continue
		}
		filter.Conditions = append(filter.Conditions, domain.Condition{Name: name, Operator: domain.Text(row["comparison_operator"]), Value: row["metadata_field_value"]})
	}
	if len(filter.Conditions) == 0 {
		return nil, usage, nil
	}
	_, err = filter.Predicates()
	return filter, usage, err
}

func plusUsage(first, second domain.Object) (domain.Object, error) {
	if first == nil {
		return second, nil
	}
	if second == nil {
		return first, nil
	}
	out := maps.Clone(second)
	num := func(o domain.Object, k string) string {
		if o[k] == nil {
			return "0"
		}
		return fmt.Sprint(o[k])
	}
	for _, key := range []string{"total_tokens", "prompt_tokens", "completion_tokens"} {
		a, err := strconv.ParseInt(num(first, key), 10, 64)
		b, e := strconv.ParseInt(num(second, key), 10, 64)
		if err != nil || e != nil || a < 0 || b < 0 || a > math.MaxInt64-b {
			return nil, domain.ErrRetrieval
		}
		if key == "total_tokens" {
			if a == 0 {
				return second, nil
			}
			if b == 0 {
				return first, nil
			}
		}
		out[key] = a + b
	}
	for _, key := range []string{"prompt_price", "completion_price", "total_price", "latency"} {
		sum := new(big.Rat)
		for _, o := range []domain.Object{first, second} {
			v := num(o, key)
			if len(v) > 64 {
				return nil, domain.ErrRetrieval
			}
			if _, err := strconv.ParseFloat(v, 64); err != nil {
				return nil, domain.ErrRetrieval
			}
			n, ok := new(big.Rat).SetString(v)
			if !ok || n.Sign() < 0 {
				return nil, domain.ErrRetrieval
			}
			sum.Add(sum, n)
		}
		if key == "latency" {
			out[key], _ = sum.Float64()
		} else {
			digits, exact := sum.FloatPrec()
			if !exact || digits > 64 {
				return nil, domain.ErrRetrieval
			}
			out[key] = sum.FloatString(digits)
		}
	}
	return out, nil
}
