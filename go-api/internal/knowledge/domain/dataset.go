package domain

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrDuplicate = identity.Reject(409, "dataset_name_duplicate", "The dataset name already exists. Please modify your dataset name.")
	ErrInUse     = identity.Reject(409, "dataset_in_use", "The dataset is being used by some apps. Please remove the dataset from the apps before deleting it.")
)

type Page struct {
	Page  int      `json:"page"`
	Limit int      `json:"limit"`
	Total int64    `json:"total"`
	More  bool     `json:"has_more"`
	Data  []Object `json:"data"`
}
type FilterPage struct {
	Page, Limit int
	Keyword     string
}

func (f FilterPage) Offset() int64 { return int64(f.Page-1) * int64(f.Limit) }
func (f FilterPage) Result(total int64, rows []Object) Page {
	if rows == nil {
		rows = []Object{}
	}
	return Page{Page: f.Page, Limit: f.Limit, Total: total, Data: rows, More: f.Offset()+int64(f.Limit) < total}
}

type DatasetFilter struct {
	FilterPage
	IDs, Tags, Creators []string
	UpgradesEnabled     bool
	All                 bool
}
type Member struct {
	ID string `json:"user_id"`
}
type DatasetChange struct {
	Name              *string  `json:"name,omitempty"`
	Description       *string  `json:"description,omitempty"`
	Provider          string   `json:"provider,omitempty"`
	Permission        string   `json:"permission,omitempty"`
	Technique         string   `json:"indexing_technique,omitempty"`
	Model             string   `json:"embedding_model,omitempty"`
	ModelProvider     string   `json:"embedding_model_provider,omitempty"`
	Retrieval         Object   `json:"retrieval_model,omitempty"`
	Summary           Object   `json:"summary_index_setting,omitempty"`
	Icon              Object   `json:"icon_info,omitempty"`
	Multimodal        *bool    `json:"is_multimodal,omitempty"`
	Members           []Member `json:"partial_member_list,omitempty"`
	ExternalID        string   `json:"external_knowledge_id,omitempty"`
	ExternalAPI       string   `json:"external_knowledge_api_id,omitempty"`
	ExternalRetrieval Object   `json:"external_retrieval_model,omitempty"`
}

func (d *DatasetChange) Validate(a Scope) error {
	if a.Dataset == "" {
		if a.Resource {
			return ErrForbidden
		}
		if d.Name == nil {
			return Invalid("Name is required.")
		}
		d.Provider = cmp.Or(d.Provider, "vendor")
		d.Permission = cmp.Or(d.Permission, "only_me")
		if a.RBAC {
			d.Permission = "all_team_members"
		}
	}
	if d.Name != nil && (utf8.RuneCountInString(*d.Name) > 40 || *d.Name == "") {
		return Invalid("Name must contain 1 to 40 characters.")
	}
	if d.Description != nil && utf8.RuneCountInString(*d.Description) > 400 {
		return Invalid("Description exceeds 400 characters.")
	}
	switch d.Provider {
	case "", "vendor", "external":
	default:
		return Invalid("Invalid provider.")
	}
	switch d.Permission {
	case "", "partial_members", "all_team_members", "only_me":
	default:
		return Invalid("Invalid permission.")
	}
	switch d.Technique {
	case "", "high_quality", "economy":
	default:
		return Invalid("Invalid indexing technique.")
	}
	if d.ExternalAPI != "" && uuid.Validate(d.ExternalAPI) != nil || utf8.RuneCountInString(d.ExternalID) > 512 {
		return Invalid("Invalid external knowledge binding.")
	}
	if d.Provider == "external" && a.Dataset == "" && (d.ExternalAPI == "" || strings.TrimSpace(d.ExternalID) == "") {
		return Invalid("External knowledge ID and API ID are required.")
	}
	if d.Technique == "economy" {
		d.Model, d.ModelProvider = "", ""
		d.Multimodal = new(bool)
	}
	if (d.Model == "") != (d.ModelProvider == "") {
		return Invalid("Embedding model provider and model are required for high quality indexing")
	}
	if d.Retrieval != nil {
		switch d.Retrieval["search_method"] {
		case nil, "semantic_search", "keyword_search", "full_text_search", "hybrid_search":
		default:
			return Invalid("Invalid search method.")
		}
	}
	return nil
}

func (d DatasetChange) MemberIDs(a Scope, current string, members []string) ([]string, error) {
	ids := make([]string, 0, len(d.Members))
	for _, m := range d.Members {
		ids = append(ids, m.ID)
	}
	ids, err := UniqueIDs(ids)
	if err != nil {
		return nil, err
	}
	if a.Role == "dataset_operator" && !a.RBAC && a.Dataset != "" {
		if d.Permission != "" && d.Permission != current {
			return nil, identity.Reject(403, "forbidden", "Dataset operators cannot change the dataset permissions.")
		}
		if d.Members != nil || d.Permission == "partial_members" {
			slices.Sort(ids)
			slices.Sort(members)
			if len(ids) == 0 || !slices.Equal(ids, members) {
				return nil, Invalid("Dataset operators cannot change the dataset permissions.")
			}
		}
	}
	if d.Permission == "only_me" || d.Permission == "all_team_members" {
		return []string{}, nil
	}
	if cmp.Or(d.Permission, current) == "partial_members" && d.Members != nil {
		return ids, nil
	}
	return nil, nil
}

// Project only fields in the published DTO. Unknown persisted settings stay
// available to the indexer without being disclosed over HTTP.
func Project(src, defaults Object) Object {
	for k := range defaults {
		if v, ok := src[k]; ok {
			defaults[k] = v
		}
	}
	return defaults
}
func Text(x any) string  { v, _ := x.(string); return v }
func Child(x any) Object { v, _ := x.(Object); return v }
func RetrievalView(raw Object, economy bool) Object {
	out := Object{"search_method": "semantic_search", "reranking_enable": false, "reranking_mode": nil,
		"reranking_model": Object{"reranking_provider_name": "", "reranking_model_name": ""},
		"weights":         nil, "top_k": 2, "score_threshold_enabled": false, "score_threshold": nil}
	for k := range out {
		v, ok := raw[k]
		if !ok || v == nil || v == "" {
			continue
		}
		switch k {
		case "reranking_model":
			out[k] = Project(Child(v), Object{"reranking_provider_name": nil, "reranking_model_name": nil})
		case "weights":
			w := Child(v)
			out[k] = Object{"weight_type": w["weight_type"], "keyword_setting": Project(Child(w["keyword_setting"]), Object{"keyword_weight": nil}), "vector_setting": Project(Child(w["vector_setting"]), Object{"vector_weight": nil, "embedding_provider_name": nil, "embedding_model_name": nil})}
		default:
			out[k] = v
		}
	}
	if economy {
		out["search_method"] = "keyword_search"
	}
	return out
}

func BuiltinMetadata() []Object {
	return []Object{
		{"id": "built-in", "name": "document_name", "type": "string"},
		{"id": "built-in", "name": "uploader", "type": "string"},
		{"id": "built-in", "name": "upload_date", "type": "time"},
		{"id": "built-in", "name": "last_update_date", "type": "time"},
		{"id": "built-in", "name": "source", "type": "string"},
	}
}
