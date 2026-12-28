package domain

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

type Index struct {
	Backend                                                 string
	Pinned                                                  bool
	Tenant, Dataset, Name, Description, Provider, Technique string
	Model, ModelProvider, Collection                        string
	Multimodal                                              bool
	KeywordNumber                                           int
	Retrieval                                               Object
}

type HitRequest struct {
	Query       *string  `json:"query"`
	Model       Object   `json:"retrieval_model"`
	External    Object   `json:"external_retrieval_model"`
	Attachments []string `json:"attachment_ids"`
}
type Options struct {
	Method           string     `json:"search_method"`
	TopK             int        `json:"top_k"`
	ThresholdEnabled bool       `json:"score_threshold_enabled"`
	Threshold        float64    `json:"score_threshold"`
	Reranking        bool       `json:"reranking_enable"`
	RerankMode       string     `json:"reranking_mode"`
	Rerank           *Selection `json:"reranking_model"`
	Weights          *Weights   `json:"weights"`
	Filter           *Filter    `json:"metadata_filtering_conditions"`
}
type Match struct {
	Segment, Document string
	Score             float64
	Children          []Object
	Files             []string
	Summary           string
}
type Hit struct {
	Match
	Data, Parent Object
}

func (r HitRequest) Validate() error {
	if r.Query == nil || *r.Query == "" && len(r.Attachments) == 0 {
		return Invalid("Query or attachment_ids is required")
	}
	if utf8.RuneCountInString(*r.Query) > 250 {
		return Invalid("Query cannot exceed 250 characters")
	}
	if _, err := UniqueIDs(r.Attachments); err != nil {
		return err
	}
	if r.Model != nil {
		for _, key := range []string{"search_method", "reranking_enable", "top_k", "score_threshold_enabled"} {
			if r.Model[key] == nil {
				return Invalid(key + " is required.")
			}
		}
	}
	return nil
}
func (k Index) Options(request Object) (Options, error) {
	if request == nil {
		request = k.Retrieval
	}
	out := Options{Method: "semantic_search", TopK: 4}
	data, err := json.Marshal(request)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err != nil || dec.Decode(&out) != nil {
		return out, Invalid("Invalid retrieval model.")
	}
	switch out.Method {
	case "semantic_search", "keyword_search", "full_text_search", "hybrid_search":
	case "":
		out.Method = "semantic_search"
	default:
		return out, Invalid("Invalid search method.")
	}
	if k.Technique == "economy" {
		out.Method = "keyword_search"
	}
	if out.TopK < 1 || out.TopK > 1<<31-1 {
		return out, Invalid("Invalid top_k.")
	}
	if !out.ThresholdEnabled {
		out.Threshold = 0
	}
	if !out.Reranking {
		out.Rerank = nil
		out.Weights = nil
	}
	return out, nil
}

func (f Filter) Predicates() ([]Condition, error) {
	if f.Logic != "" && f.Logic != "and" && f.Logic != "or" {
		return nil, Invalid("Invalid metadata logical operator.")
	}
	normalized := []Condition{}
	for _, c := range f.Conditions {
		if c.Name == "" {
			return nil, Invalid("Missing metadata field name.")
		}
		if c.Value == nil && c.Operator != "empty" && c.Operator != "not empty" {
			continue
		}
		switch c.Operator {
		case "is", "is not", "contains", "not contains", "start with", "end with", "empty", "not empty", ">", "<", ">=", "<=":
		case "=":
			c.Operator = "is"
		case "≠", "!=":
			c.Operator = "is not"
		case "before":
			c.Operator = "<"
		case "after":
			c.Operator = ">"
		case "≤":
			c.Operator = "<="
		case "≥":
			c.Operator = ">="
		case "in", "not in":
			var values []string
			switch list := c.Value.(type) {
			case []string:
				values = list
			case []any:
				for _, v := range list {
					s, ok := v.(string)
					if !ok {
						return nil, Invalid("Invalid metadata list.")
					}
					values = append(values, s)
				}
			case string:
				for _, item := range strings.Split(list, ",") {
					if v := strings.TrimSpace(item); v != "" {
						values = append(values, v)
					}
				}
			default:
				return nil, Invalid("Invalid metadata list.")
			}
			if values == nil {
				values = []string{}
			}
			c.Value = values
		default:
			return nil, Invalid("Invalid metadata comparison operator.")
		}
		normalized = append(normalized, c)
	}
	return normalized, nil
}
