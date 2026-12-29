// Package domain describes retrieval independently of workflow execution,
// the vector backend and the externally managed KnowledgeFS service.
package domain

import (
	"context"
	"errors"
)

type Object = map[string]any

var ErrExternalRetrieval = errors.New("external knowledge retrieval failed")
var ErrRetrieval = errors.New("knowledge retrieval is unavailable")

// Caller is populated by the authenticated host, never by the graph.
type Caller struct {
	Tenant, App, User, Role, Workflow, Run string
	// An authorized delegated Agent runs in App, while the end user
	// remains a member of the app that started the call tree.
	SourceApp string `json:"-"`
}

func (s Caller) Valid() bool {
	return s.Tenant != "" && s.App != "" && s.User != "" && (s.Role == "account" || s.Role == "end-user")
}

type Model struct {
	Provider   string `json:"provider"`
	Name       string `json:"name"`
	Mode       string `json:"mode"`
	Parameters Object `json:"completion_params"`
}

type Condition struct {
	Name      string `json:"name"`
	Operator  string `json:"comparison_operator"`
	Value     any    `json:"value"`
	FieldType string `json:"metadata_type,omitempty"`
}

type Filter struct {
	Logic      string      `json:"logical_operator"`
	Conditions []Condition `json:"conditions"`
}

type Weights struct {
	Vector struct {
		Weight   float64 `json:"vector_weight"`
		Provider string  `json:"embedding_provider_name"`
		Model    string  `json:"embedding_model_name"`
	} `json:"vector_setting"`
	Keyword struct {
		Weight float64 `json:"keyword_weight"`
	} `json:"keyword_setting"`
}

type Selection struct {
	Provider string `json:"reranking_provider_name"`
	Model    string `json:"reranking_model_name"`
}

type Search struct {
	Caller                     Caller
	Datasets, Attachments      []string
	Query, Mode, RetrieverFrom string
	Model, MetadataModel       *Model
	FilterMode                 string
	Filter                     *Filter
	TopK                       int
	ScoreThreshold             float64
	Rerank                     bool
	RerankMode                 string
	Reranker                   *Selection
	Weights                    *Weights
}

type Result struct {
	Sources []Object
	Context string
	Usage   Object
}

type Retrieve func(context.Context, Search) (Result, error)

// Images maps positions in the verified candidate set to tenant upload IDs.
// Load is supplied by the host only after resolving current file ownership.
type RerankImages struct {
	Query             string
	Documents         map[int]string
	KeepWithoutVision bool
	Load              func(context.Context, string) (string, error)
}
type RerankRequest struct {
	Images    *RerankImages
	Caller    Caller
	Model     *Selection
	Query     string
	Documents []string
	TopN      int
	Threshold *float64
}
type Score struct {
	Index int     `json:"index"`
	Score float64 `json:"score"`
}
type Ranking struct {
	Unchanged bool
	Model     Selection
	Docs      []Score
}
type Rerank func(context.Context, RerankRequest) (Ranking, error)

func HasVision(schema Object) bool {
	switch features := schema["features"].(type) {
	case []string:
		for _, f := range features {
			if f == "vision" {
				return true
			}
		}
	case []any:
		for _, f := range features {
			if f == "vision" {
				return true
			}
		}
	}
	return false
}
