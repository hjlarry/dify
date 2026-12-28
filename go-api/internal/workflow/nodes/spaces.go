package nodes

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type spaceConfig struct {
	retrievalConfig
	Spaces    []string `json:"control_space_ids"`
	Mode      string
	TopN      int           `json:"top_n"`
	Reranker  *rerankModel  `json:"reranking_model"`
	Threshold *float64      `json:"score_threshold"`
	Filters   engine.Fields `json:"metadata_filters"`
}

func spaceMode(s string) bool { return s == "fast" || s == "deep" || s == "research" }

func (c *spaceConfig) validate(r engine.Reader) error {
	if len(c.Spaces) == 0 || len(c.Spaces) > 10 || c.TopN < 1 || c.TopN > 100 || c.Threshold != nil && (*c.Threshold < 0 || *c.Threshold > 1) || c.Mode != "" && !spaceMode(c.Mode) {
		return spaceError("Invalid Agent Knowledge Retrieval settings")
	}
	var ids []string
	for _, raw := range c.Spaces {
		id := strings.TrimSpace(raw)
		if id == "" || utf8.RuneCountInString(raw) > 1000 {
			return spaceError("Invalid Agent Knowledge Base ID")
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	c.Spaces = ids
	if _, err := c.Reranker.selection(); err != nil {
		return spaceError("Invalid workflow rerank model")
	}
	return c.resolve(r, true)
}

func (c *spaceConfig) filters(ctx context.Context, rt RetrievalRuntime, query string) (*knowledge.AutomaticFilter, error) {
	normalized := engine.Fields{}
	for k, v := range c.Filters {
		switch k {
		case "created_after", "created_before", "custom_metadata", "document_types", "freshness_statuses", "node_kinds", "source_ids":
			a, b, _ := strings.Cut(k, "_")
			k = a + strings.ToUpper(b[:1]) + b[1:]
		case "createdAfter", "createdBefore", "customMetadata", "documentTypes", "freshnessStatuses", "nodeKinds", "sourceIds", "entities", "languages", "tags":
		default:
			return nil, spaceError("Invalid knowledge retrieval filters")
		}
		if _, ok := normalized[k]; ok {
			return nil, spaceError("Duplicate knowledge retrieval filter")
		}
		if v != nil {
			normalized[k] = v
		}
	}
	c.Filters = normalized
	logic := "or"
	if c.Filter != nil {
		logic = c.Filter.Logic
	}
	var outcome *knowledge.AutomaticFilter
	var conditions []knowledge.Condition
	switch c.FilterMode {
	case "automatic":
		if query == "" {
			return &knowledge.AutomaticFilter{Metrics: engine.Fields{"applied": false, "reason": "empty_query"}}, nil
		}
		if rt.Automatic == nil {
			return nil, knowledge.ErrRetrieval
		}
		got, err := rt.Automatic(ctx, knowledge.AutomaticFilterRequest{Caller: rt.Caller, Query: query, Spaces: slices.Clone(c.Spaces), Model: c.MetadataModel})
		if err != nil {
			return nil, err
		}
		outcome = &got
		conditions = got.Conditions
	case "manual":
		if c.Filter != nil {
			conditions = c.Filter.Conditions
		}
	}
	var data []any
	for _, cond := range conditions {
		if cond.Value == nil && cond.Operator != "empty" && cond.Operator != "not empty" {
			continue
		}
		if cond.FieldType != "time" && cond.FieldType != "number" && cond.FieldType != "string" {
			return nil, spaceError("Invalid metadata field type")
		}
		item := engine.Fields{"name": cond.Name, "fieldType": cond.FieldType, "comparisonOperator": cond.Operator}
		if cond.Value != nil {
			item["value"] = cond.Value
		}
		data = append(data, item)
	}
	if len(data) > 0 {
		c.Filters["customMetadata"] = engine.Fields{"logicalOperator": logic, "conditions": data}
	}
	return outcome, nil
}

func issueImages(ctx context.Context, rt RetrievalRuntime, files []engine.File) ([]knowledge.QueryImage, []any, error) {
	if len(files) > 4 {
		return nil, nil, spaceError("Agent Knowledge Base query attachments must contain at most 4 images")
	}
	var refs []knowledge.QueryImage
	var inputs []any
	var total int64
	seen := map[string]bool{}
	for _, f := range files {
		if rt.Image == nil || f.Type != "image" {
			return nil, nil, spaceError("Invalid query image")
		}
		ref, err := rt.Image(ctx, rt.Caller, f)
		if err != nil {
			return nil, nil, err
		}
		if ref.Upload == "" || ref.Grant == "" || ref.Size <= 0 || !strings.HasPrefix(ref.Media, "image/") {
			return nil, nil, spaceError("Invalid query image reference")
		}
		if seen[ref.Upload] {
			return nil, nil, spaceError("Workflow query images must not contain duplicate files")
		}
		if ref.Size > (32<<20)-total {
			return nil, nil, spaceError("Workflow query images exceed aggregate max bytes 33554432")
		}
		total += ref.Size
		seen[ref.Upload] = true
		refs = append(refs, ref)
		name := f.Filename
		if name == "" {
			name = ref.Upload
		}
		inputs = append(inputs, engine.Fields{"filename": name, "mime_type": ref.Media, "size": ref.Size})
	}
	return refs, inputs, nil
}

// KnowledgeSpaces fans out only through the app-bound KnowledgeFS port.
// Results retain declaration order regardless of request completion order.
func KnowledgeSpaces(rt RetrievalRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		start := time.Now()
		var out engine.Result
		if !rt.Caller.Valid() || rt.Space == nil {
			return out, knowledge.ErrRetrieval
		}
		c := spaceConfig{TopN: 10}
		if err := in.Node.Decode(&c); err != nil {
			return out, err
		}
		if err := c.validate(in.Variables); err != nil {
			return out, err
		}
		query, files, err := c.inputs(in.Variables, true)
		if err != nil {
			return out, err
		}
		query = strings.TrimSpace(query)
		if utf8.RuneCountInString(query) > 16000 {
			return out, spaceError("Agent Knowledge Base query variable must contain at most 16000 characters")
		}
		images, imageInputs, err := issueImages(ctx, rt, files)
		if err != nil {
			return out, err
		}
		if query == "" && len(images) == 0 {
			return out, spaceError("Agent Knowledge Retrieval requires a query text or at least one query image")
		}
		auto, err := c.filters(ctx, rt, query)
		if err != nil {
			return out, err
		}
		var usage engine.Fields
		if auto != nil {
			usage = auto.Usage
		}
		if err := retrievalUsage(&out, usage); err != nil {
			return out, err
		}
		responses := make([]knowledge.SpaceResult, len(c.Spaces))
		base := knowledge.SpaceQuery{Caller: rt.Caller, Query: query, QueryID: uuid.NewString(), Images: images, Mode: c.Mode, Filters: c.Filters}
		group, worker := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for i, id := range c.Spaces {
			group.Go(func() error {
				if err := worker.Err(); err != nil {
					return err
				}
				request := base
				request.ControlSpace = id
				result, err := rt.Space(worker, request)
				if err != nil {
					return err
				}
				if len(result.Items) > 100 || !spaceMode(result.Mode) || result.Trace == "" || result.Metrics.TotalMS < 0 || math.IsNaN(result.Metrics.TotalMS) || math.IsInf(result.Metrics.TotalMS, 0) {
					return spaceContract("Invalid KnowledgeFS retrieval response")
				}
				responses[i] = result
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return out, err
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		items, ranking, err := c.merge(ctx, rt, query, responses)
		if err != nil {
			return out, err
		}
		if ranking["candidate_count"] == 0 && rt.Capture != nil && query != "" {
			for i, r := range responses {
				req := knowledge.SpaceQuery{Caller: rt.Caller, Query: query, QueryID: base.QueryID, ControlSpace: c.Spaces[i]}
				rt.Capture(ctx, req, r)
			}
		}
		metrics := c.metrics(responses, ranking, start)
		if auto != nil {
			metrics["metadata_filtering"] = auto.Metrics
		}
		v, err := engine.OrderedObjects(items, spaceLayout)
		if err != nil {
			return out, err
		}
		out.Inputs = engine.Fields{"query": query}
		if len(images) > 0 {
			out.Inputs["query_images"] = imageInputs
		}
		out.Process = engine.Fields{"knowledge_fs": metrics}
		out.Outputs = engine.Fields{"result": v, "metrics": metrics}
		out.Order = []string{"result", "metrics"}
		return out, nil
	}
}

func spaceContract(message string) error {
	return &engine.NodeError{Type: "KnowledgeFSRetrievalContractError", Message: message}
}
