package nodes

import (
	"bytes"
	"encoding/json"
	"strings"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Decode the editor's sets into a detached wire representation. In particular
// editor row IDs must not be forwarded to the Agent metadata condition DTO.
type nativeSet struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Datasets    []struct {
		ID          string  `json:"id"`
		Name        *string `json:"name"`
		Description *string `json:"description"`
	} `json:"datasets"`
	Query struct {
		Mode  string  `json:"mode"`
		Value *string `json:"value"`
	} `json:"query"`
	Retrieval engine.Fields `json:"retrieval"`
	Metadata  struct {
		Mode   string            `json:"mode"`
		Model  *knowledge.Model  `json:"model_config"`
		Filter *knowledge.Filter `json:"conditions"`
	} `json:"metadata_filtering"`
}

func NativeKnowledge(saved []engine.Fields, pool engine.Reader) (engine.Fields, error) {
	if len(saved) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		return nil, domain.ErrAgentRequest
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var sets []nativeSet
	if d.Decode(&sets) != nil {
		return nil, domain.ErrAgentRequest
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for i := range sets {
		s := &sets[i]
		s.ID = strings.TrimSpace(s.ID)
		s.Name = strings.TrimSpace(s.Name)
		key := strings.ToLower(s.Name)
		if s.ID == "" || s.Name == "" || ids[s.ID] || names[key] || len(s.Datasets) == 0 {
			return nil, domain.ErrAgentRequest
		}
		ids[s.ID], names[key] = true, true
		seen := map[string]bool{}
		for j := range s.Datasets {
			ds := &s.Datasets[j]
			ds.ID = strings.TrimSpace(ds.ID)
			if ds.ID == "" || seen[ds.ID] {
				return nil, domain.ErrAgentRequest
			}
			seen[ds.ID] = true
		}
		switch s.Query.Mode {
		case "user_query":
			if s.Query.Value == nil || strings.TrimSpace(*s.Query.Value) == "" {
				return nil, domain.ErrAgentRequest
			}
		case "generated_query":
		default:
			return nil, domain.ErrAgentRequest
		}
		r := s.Retrieval
		switch r["mode"] {
		case "multiple":
			top, ok := r["top_k"].(json.Number)
			k, err := top.Int64()
			if !ok || err != nil || k < 1 {
				return nil, domain.ErrAgentRequest
			}
		case "single":
			if r["model"] == nil {
				return nil, domain.ErrAgentRequest
			}
		default:
			return nil, domain.ErrAgentRequest
		}
		if r["score_threshold"] == nil {
			r["score_threshold"] = 0
		}
		if weights, ok := r["weights"].(engine.Fields); ok {
			for k, v := range weights {
				if v == nil || k != "vector_setting" && k != "keyword_setting" {
					delete(weights, k)
				}
			}
			if len(weights) == 0 {
				r["weights"] = nil
			}
		}
		switch s.Metadata.Mode {
		case "":
			s.Metadata.Mode = "disabled"
		case "disabled":
		case "automatic":
			if s.Metadata.Model == nil {
				return nil, domain.ErrAgentRequest
			}
		case "manual":
			f := s.Metadata.Filter
			if f == nil || len(f.Conditions) == 0 {
				return nil, domain.ErrAgentRequest
			}
			if pool != nil {
				for j := range f.Conditions {
					c := &f.Conditions[j]
					if c.Operator == "empty" || c.Operator == "not empty" {
						continue
					}
					if c.Value, err = nativeFilterValue(pool, c.Value); err != nil {
						return nil, err
					}
				}
			}
		default:
			return nil, domain.ErrAgentRequest
		}
	}
	return engine.Fields{"execution_context": "execution_context", "sets": sets}, nil
}

func nativeFilterValue(pool engine.Reader, raw any) (any, error) {
	switch value := raw.(type) {
	case string:
		return nativeFilterText(pool, value, false)
	case []any:
		list := make([]string, len(value))
		for i, elem := range value {
			text, ok := elem.(string)
			if !ok {
				return nil, domain.ErrAgentRequest
			}
			item, err := nativeFilterText(pool, text, true)
			if err != nil {
				return nil, err
			}
			list[i] = item.(string)
		}
		return list, nil
	case nil, json.Number:
		return raw, nil
	default:
		return nil, domain.ErrAgentRequest
	}
}

// Only whole scalar references keep their numeric type. A missing reference
// must stop the run, since dropping it could widen the dataset filter.
func nativeFilterText(pool engine.Reader, text string, asString bool) (any, error) {
	parts := engine.ParseTemplate(text)
	var b strings.Builder
	for _, part := range parts {
		if part.Selector == nil {
			b.WriteString(part.Text)
			continue
		}
		v, ok := pool.Get(part.Selector)
		if !ok {
			return nil, domain.ErrAgentRequest
		}
		if len(parts) == 1 {
			if !asString {
				switch x := v.Raw().(type) {
				case nil, string, int64, float64, json.Number:
					return x, nil
				}
			}
			return v.Diagnostic(), nil
		}
		b.WriteString(v.Text())
	}
	return b.String(), nil
}
