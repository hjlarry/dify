package domain

import (
	"strings"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var (
	ErrDatasetTenant  = errtext.New("Dataset does not belong to caller tenant.")
	ErrDatasetMissing = errtext.New("Dataset not found.")
)

// The legacy knowledge layer sends scoped app claims without a session or a
// snapshot. Only the authenticated inner endpoint accepts this wire format.
type AgentKnowledgeRequest struct {
	Caller struct {
		Tenant string `json:"tenant_id"`
		User   string `json:"user_id"`
		App    string `json:"app_id"`
		Role   string `json:"user_from"`
		Origin string `json:"invoke_from"`
	} `json:"caller"`
	Datasets    []string `json:"dataset_ids"`
	Query       string   `json:"query"`
	Attachments []string `json:"attachment_ids"`
	Retrieval   struct {
		Mode       string  `json:"mode"`
		TopK       *int    `json:"top_k"`
		Threshold  float64 `json:"score_threshold"`
		RerankMode string  `json:"reranking_mode"`
		Rerank     *bool   `json:"reranking_enable"`
		Reranker   *struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		} `json:"reranking_model"`
		Weights *knowledge.Weights `json:"weights"`
		Model   *knowledge.Model   `json:"model"`
	} `json:"retrieval"`
	Metadata struct {
		Mode   string            `json:"mode"`
		Model  *knowledge.Model  `json:"model_config"`
		Filter *knowledge.Filter `json:"conditions"`
	} `json:"metadata_filtering"`
}

func (r AgentKnowledgeRequest) Search() (knowledge.Search, error) {
	c, t, m := r.Caller, r.Retrieval, r.Metadata
	s := knowledge.Search{
		Caller: knowledge.Caller{Tenant: c.Tenant, App: c.App, User: c.User, Role: c.Role}, Query: strings.TrimSpace(r.Query),
		Mode: t.Mode, ScoreThreshold: t.Threshold, RerankMode: t.RerankMode, Rerank: t.Rerank == nil || *t.Rerank, Model: t.Model, Weights: t.Weights,
		MetadataModel: m.Model, FilterMode: m.Mode, Filter: m.Filter,
	}
	if !s.Caller.Valid() || c.Origin == "" || uuid.Validate(c.App) != nil || uuid.Validate(c.Tenant) != nil || uuid.Validate(c.User) != nil || len(r.Datasets) == 0 || s.Query == "" && len(r.Attachments) == 0 {
		return s, ErrInvalid
	}
	var err error
	if s.Datasets, err = knowledge.UniqueIDs(r.Datasets); err != nil {
		return s, ErrInvalid
	}
	if s.Attachments, err = knowledge.UniqueIDs(r.Attachments); err != nil {
		return s, ErrInvalid
	}
	for _, v := range []*knowledge.Model{t.Model, m.Model} {
		if v != nil && (v.Provider == "" || v.Name == "" || v.Mode == "") {
			return s, ErrInvalid
		}
	}
	if t.TopK != nil {
		s.TopK = *t.TopK
		if s.TopK < 1 {
			return s, ErrInvalid
		}
	}
	if s.RerankMode == "" {
		s.RerankMode = "reranking_model"
	}
	if v := t.Reranker; v != nil {
		if v.Provider == "" || v.Model == "" {
			return s, ErrInvalid
		}
		s.Reranker = &knowledge.Selection{Provider: v.Provider, Model: v.Model}
	}
	switch s.Mode {
	case "single":
		if s.Model == nil || s.Query == "" {
			return s, ErrInvalid
		}
	case "multiple":
		if s.TopK == 0 || s.Rerank && s.RerankMode == "weighted_score" && s.Weights == nil {
			return s, ErrInvalid
		}
	default:
		return s, ErrInvalid
	}
	switch m.Mode {
	case "automatic":
		if m.Model == nil {
			return s, ErrInvalid
		}
	case "manual":
		if m.Filter == nil || len(m.Filter.Conditions) == 0 {
			return s, ErrInvalid
		}
	case "", "disabled":
		s.FilterMode = "disabled"
	default:
		return s, ErrInvalid
	}
	if m.Filter != nil {
		if _, err = m.Filter.Predicates(); err != nil {
			return s, ErrInvalid
		}
	}
	return s, nil
}
