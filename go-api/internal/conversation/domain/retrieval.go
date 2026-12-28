package domain

import (
	"encoding/json"
	"regexp"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type datasetRef struct {
	Dataset struct {
		Enabled bool
		ID      string
	}
}
type retrieval struct {
	Mode          string `json:"retrieval_model"`
	Datasets      struct{ Datasets []datasetRef }
	TopK          int                  `json:"top_k"`
	Threshold     float64              `json:"score_threshold"`
	Enabled       bool                 `json:"score_threshold_enabled"`
	Rerank        *bool                `json:"reranking_enabled"`
	RerankMode    string               `json:"reranking_mode"`
	Reranker      *knowledge.Selection `json:"reranking_model"`
	Weights       *knowledge.Weights
	FilterMode    string            `json:"metadata_filtering_mode"`
	Filter        *knowledge.Filter `json:"metadata_filtering_conditions"`
	MetadataModel *knowledge.Model  `json:"metadata_model_config"`
}

func (c Caller) KnowledgeCaller() knowledge.Caller {
	return knowledge.Caller{Tenant: c.Tenant, App: c.App, User: c.User, Role: c.Role}
}

func (c Caller) Source() string {
	switch c.Origin {
	case "service-api":
		return "api"
	case "web-app":
		return "web_app"
	case "explore":
		return "explore_app"
	case "openapi":
		return "openapi"
	default:
		return "dev"
	}
}

var metadataInput = regexp.MustCompile(`\{\{[\pL\pN_]+\}\}`)
var metadataSpace = regexp.MustCompile(`[\r\n\t]+`)

func (d Direct) Search(modelMode string) (knowledge.Search, error) {
	c := retrieval{Mode: "multiple", TopK: 4, RerankMode: "reranking_model"}
	var agent struct {
		Enabled bool
		Tools   []datasetRef
	}
	var r knowledge.Search
	if len(d.Config.Datasets) > 0 && json.Unmarshal(d.Config.Datasets, &c) != nil || len(d.Config.Agent) > 0 && json.Unmarshal(d.Config.Agent, &agent) != nil {
		return r, ErrConfig
	}
	datasets := c.Datasets.Datasets
	if agent.Enabled {
		datasets = append(datasets, agent.Tools...)
	}
	for _, item := range datasets {
		if item.Dataset.Enabled && item.Dataset.ID != "" {
			r.Datasets = append(r.Datasets, item.Dataset.ID)
		}
	}
	if len(r.Datasets) == 0 {
		return r, nil
	}
	r.Caller, r.Mode, r.Query, r.RetrieverFrom = d.KnowledgeCaller(), c.Mode, d.Query, d.Source()
	if d.Mode == "completion" && d.Config.DatasetQuery != "" {
		r.Query, _ = d.Values[d.Config.DatasetQuery].(string)
	}
	if r.Mode == "single" {
		r.Model = &knowledge.Model{Provider: d.Provider, Name: d.Model, Mode: modelMode, Parameters: d.Parameters}
	} else {
		r.TopK, r.Rerank, r.RerankMode, r.Reranker, r.Weights = c.TopK, c.Rerank == nil || *c.Rerank, c.RerankMode, c.Reranker, c.Weights
		if c.Enabled {
			r.ScoreThreshold = c.Threshold
		}
	}
	r.FilterMode, r.Filter, r.MetadataModel = c.FilterMode, c.Filter, c.MetadataModel
	if r.FilterMode == "manual" && r.Filter != nil && len(d.Values) > 0 {
		for i, cond := range r.Filter.Conditions {
			if s, ok := cond.Value.(string); ok {
				replaced := metadataInput.ReplaceAllStringFunc(s, func(raw string) string {
					if val, exists := d.Values[raw[2:len(raw)-2]]; exists {
						if value, err := engine.NewValue(val); err == nil {
							return value.Diagnostic()
						}
					}
					return raw
				})
				r.Filter.Conditions[i].Value = strings.TrimSpace(metadataSpace.ReplaceAllString(replaced, " "))
			}
		}
	}
	return r, nil
}
