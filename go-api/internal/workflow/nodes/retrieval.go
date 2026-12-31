package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type RetrievalRuntime struct {
	Caller    knowledge.Caller
	Legacy    knowledge.Retrieve
	Space     knowledge.SpaceRetrieve
	Rerank    knowledge.Rerank
	Image     func(context.Context, knowledge.Caller, engine.File) (knowledge.QueryImage, error)
	Automatic func(context.Context, knowledge.AutomaticFilterRequest) (knowledge.AutomaticFilter, error)
	Capture   func(context.Context, knowledge.SpaceQuery, knowledge.SpaceResult)
}

type retrievalConfig struct {
	Query         any               `json:"query_variable_selector"`
	Files         any               `json:"query_attachment_selector"`
	FilterMode    string            `json:"metadata_filtering_mode"`
	Filter        *knowledge.Filter `json:"metadata_filtering_conditions"`
	MetadataModel *knowledge.Model  `json:"metadata_model_config"`
}

type rerankModel struct {
	Provider, Model string
	knowledge.Selection
}

func (m *rerankModel) selection() (*knowledge.Selection, error) {
	if m == nil {
		return nil, nil
	}
	selected := m.Selection
	if m.Provider != "" {
		selected.Provider = m.Provider
	}
	if m.Model != "" {
		selected.Model = m.Model
	}
	if selected.Provider == "" || selected.Model == "" {
		return nil, errors.New("invalid reranking model")
	}
	return &selected, nil
}

type legacyRetrieval struct {
	retrievalConfig
	Datasets []string                         `json:"dataset_ids"`
	Mode     string                           `json:"retrieval_mode"`
	Single   *struct{ Model knowledge.Model } `json:"single_retrieval_config"`
	Multiple *struct {
		TopK      int                `json:"top_k"`
		Threshold float64            `json:"score_threshold"`
		Mode      string             `json:"reranking_mode"`
		Enabled   *bool              `json:"reranking_enable"`
		Reranker  *rerankModel       `json:"reranking_model"`
		Weights   *knowledge.Weights `json:"weights"`
	} `json:"multiple_retrieval_config"`
}

func (c legacyRetrieval) request(scope knowledge.Caller, query string, files []engine.File) (knowledge.Search, error) {
	req := knowledge.Search{Caller: scope, Datasets: c.Datasets, Mode: c.Mode, Query: query, FilterMode: c.FilterMode, Filter: c.Filter, MetadataModel: c.MetadataModel}
	switch c.Mode {
	case "single":
		if c.Single == nil || c.Single.Model.Name == "" || c.Single.Model.Provider == "" {
			return req, errors.New("single_retrieval_config is required for single retrieval mode")
		}
		req.Model = &c.Single.Model
	case "multiple":
		multi := c.Multiple
		if multi == nil || multi.TopK < 1 {
			return req, errors.New("multiple_retrieval_config is required")
		}
		req.TopK, req.ScoreThreshold, req.RerankMode = multi.TopK, multi.Threshold, multi.Mode
		req.Rerank = multi.Enabled == nil || *multi.Enabled
		switch multi.Mode {
		case "", "reranking_model":
			req.RerankMode = "reranking_model"
			var err error
			req.Reranker, err = multi.Reranker.selection()
			if err != nil {
				return req, err
			}
		case "weighted_score":
			if multi.Weights == nil {
				return req, errors.New("weights is required")
			}
			req.Weights = multi.Weights
		}
		for _, f := range files {
			if id := f.RelatedID(); id != "" && !strings.HasPrefix(id, "dify-file-ref:") {
				req.Attachments = append(req.Attachments, id)
			}
		}
	default:
		return req, errors.New("invalid retrieval mode")
	}
	return req, nil
}

func KnowledgeRetrieval(rt RetrievalRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		out := engine.Result{Inputs: engine.Fields{}, Process: engine.Fields{}, Outputs: engine.Fields{}, Metadata: engine.Fields{}}
		var c legacyRetrieval
		if err := in.Node.Decode(&c); err != nil {
			return out, err
		}
		if empty(c.Query) && empty(c.Files) {
			return out, nil
		}
		query, files, err := c.inputs(in.Variables, false)
		if err != nil {
			return out, err
		}
		if !empty(c.Query) {
			out.Inputs["query"] = query
		}
		if !empty(c.Files) {
			out.Inputs["attachments"] = files
		}
		if err = c.resolve(in.Variables, false); err != nil {
			return out, err
		}
		var result knowledge.Result
		if c.Mode != "single" || query != "" {
			if !rt.Caller.Valid() || rt.Legacy == nil {
				return out, knowledge.ErrRetrieval
			}
			req, err := c.request(rt.Caller, query, files)
			if err != nil {
				return out, err
			}
			result, err = rt.Legacy(ctx, req)
			if err != nil {
				return out, err
			}
		}
		if err := retrievalUsage(&out, result.Usage); err != nil {
			return out, err
		}
		v, err := engine.OrderedObjects(result.Sources, sourceLayout)
		if err != nil {
			return out, err
		}
		out.Outputs["result"] = v
		out.Order = []string{"result"}
		return out, nil
	}
}

func retrievalUsage(out *engine.Result, usage engine.Fields) error {
	if usage == nil {
		usage = engine.Fields{"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0, "total_price": "0", "currency": "USD"}
	}
	b, err := json.Marshal(usage)
	if err != nil || json.Unmarshal(b, &out.Usage) != nil || out.Usage.Total < 0 || out.Usage.Prompt < 0 || out.Usage.Completion < 0 || math.MaxInt64-out.Usage.Prompt < out.Usage.Completion {
		return knowledge.ErrRetrieval
	}
	out.Process = engine.Fields{"usage": usage}
	out.Metadata = engine.Fields{"total_tokens": out.Usage.Total, "total_price": usage["total_price"], "currency": usage["currency"]}
	return nil
}

func retrievalPath(raw any, spaces bool) (engine.Selector, error) {
	if empty(raw) {
		return nil, nil
	}
	if s, ok := raw.(string); ok && !spaces {
		path := strings.Split(s, ".")
		if len(path) >= 2 {
			return path, nil
		}
	}
	path, err := asSelector(raw)
	if err != nil || spaces && len(path) > 10 {
		return nil, engine.ErrSelector
	}
	if spaces {
		for i, key := range path {
			path[i] = strings.TrimSpace(key)
			if path[i] == "" {
				return nil, engine.ErrSelector
			}
		}
	}
	return path, nil
}

func (c retrievalConfig) inputs(r engine.Reader, spaces bool) (string, []engine.File, error) {
	q, err := retrievalPath(c.Query, spaces)
	if err != nil {
		return "", nil, err
	}
	a, err := retrievalPath(c.Files, spaces)
	if err != nil {
		return "", nil, err
	}
	var query string
	var files []engine.File
	if len(q) > 0 {
		value, ok := r.Get(q)
		switch {
		case !ok && spaces:
		case !ok || value.Kind() != engine.String || value.Sensitive():
			if spaces {
				return "", nil, spaceError("Agent Knowledge Base query variable must be a string")
			}
			return "", nil, errtext.New("Query variable is not string type.")
		default:
			query = value.Text()
		}
	}
	if len(a) > 0 {
		v, _ := r.Get(a)
		switch v.Kind() {
		case engine.FileKind:
			files = []engine.File{v.Raw().(engine.File)}
		case engine.ArrayFile:
			files = []engine.File{}
			for _, item := range v.Raw().([]any) {
				files = append(files, item.(engine.File))
			}
		default:
			if spaces {
				return "", nil, spaceError("Agent Knowledge Base query attachment variable must be a file or array of files")
			}
			return "", nil, errtext.New("Attachments variable is not array file or file type.")
		}
	}
	return query, files, nil
}

func (c *retrievalConfig) resolve(r engine.Reader, spaces bool) error {
	if c.FilterMode == "" {
		c.FilterMode = "disabled"
	}
	switch c.FilterMode {
	case "disabled", "automatic", "manual":
	default:
		return engine.ErrType
	}
	if c.Filter == nil {
		return nil
	}
	if c.Filter.Logic == "" {
		c.Filter.Logic = "and"
	}
	if c.Filter.Logic != "and" && c.Filter.Logic != "or" {
		return engine.ErrType
	}
	if spaces && len(c.Filter.Conditions) > 50 {
		return engine.ErrType
	}
	for i := range c.Filter.Conditions {
		condition := &c.Filter.Conditions[i]
		if condition.Name == "" {
			return engine.ErrType
		}
		switch condition.Operator {
		case "contains", "not contains", "start with", "end with", "is", "is not", "empty", "not empty", "in", "not in", "=", "≠", ">", "<", "≥", "≤", "before", "after":
		default:
			return engine.ErrType
		}
		switch v := condition.Value.(type) {
		case string:
			condition.Value = filterScalar(r, v, false)
		case []any:
			if spaces {
				return engine.ErrType
			}
			list := make([]string, len(v))
			for j, item := range v {
				text, ok := item.(string)
				if !ok {
					return engine.ErrType
				}
				list[j] = filterScalar(r, text, true).(string)
			}
			condition.Value = list
		case nil, float64, int64:
		case json.Number:
			value, err := engine.NewValue(v)
			if err != nil {
				return err
			}
			condition.Value = value.Raw()
		default:
			return engine.ErrType
		}
	}
	return nil
}

func filterScalar(r engine.Reader, s string, asString bool) any {
	parts := r.Render(s)
	if len(parts) != 1 {
		return parts.Text()
	}
	v := parts[0]
	if !asString {
		switch x := v.Raw().(type) {
		case nil, string, int64, float64, json.Number:
			return x
		}
	}
	return v.Diagnostic()
}

func spaceError(message string) error {
	return &engine.NodeError{Type: "KnowledgeFSRetrievalConfigurationError", Message: message}
}

// Mirrors services/knowledge/entities/retrieval.py Source.model_dump(by_alias=True).
var sourceLayout = engine.ObjectLayout{
	Keys: []string{"metadata", "title", "files", "content", "summary"},
	Children: map[string]engine.ObjectLayout{
		"metadata": {Keys: []string{"_source", "dataset_id", "dataset_name", "document_id", "document_name", "data_source_type", "segment_id", "retriever_from", "score", "child_chunks", "segment_hit_count", "segment_word_count", "segment_position", "segment_index_node_hash", "doc_metadata", "position"}, Children: map[string]engine.ObjectLayout{
			"child_chunks": {Keys: []string{"id", "content", "position", "score"}},
		}},
		"files": {Keys: []string{"id", "name", "extension", "mime_type", "source_url", "size"}},
	},
}

// RetrievalSource exposes only the fields in the legacy citation contract.
// In particular the full context, internal paths and child chunks are not
// copied to the message metadata.
func RetrievalSource(item engine.Fields) engine.Fields {
	m, _ := item["metadata"].(engine.Fields)
	source := engine.Fields{"content": item["content"], "summary": item["summary"], "files": item["files"],
		"hit_count": m["segment_hit_count"], "word_count": m["segment_word_count"], "index_node_hash": m["segment_index_node_hash"],
		"title": nil, "knowledge_fs_citation": nil, "document_asset_id": nil, "document_revision": nil, "document_version": nil}
	for _, key := range []string{"position", "dataset_id", "dataset_name", "document_id", "document_name", "data_source_type", "segment_id", "retriever_from", "score", "segment_position", "page", "doc_metadata"} {
		source[key] = m[key]
	}
	return source
}
