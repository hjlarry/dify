package transport

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func openSetting(b *httpserver.OpenBody, key string) object {
	raw, _ := b.Take(key, false)
	if raw == nil {
		return nil
	}
	v, ok := raw.(object)
	if !ok {
		b.Reject(key, "dict_type", "Input should be a valid dictionary")
	}
	return v
}

func openChoice(b *httpserver.OpenBody, key string, choices ...string) string {
	v := b.String(key, false, 0)
	if v == nil {
		return ""
	}
	if !slices.Contains(choices, *v) {
		b.Reject(key, "enum", "Input should be one of "+strings.Join(choices, ", "))
	}
	return *v
}

func openNonempty(b *httpserver.OpenBody, key string, required bool, max int) *string {
	raw, present := b.Take(key, required)
	if !present {
		return nil
	}
	text, ok := raw.(string)
	if !ok {
		b.Reject(key, "string_type", "Input should be a valid string")
		return nil
	}
	if text == "" {
		b.Reject(key, "string_too_short", "String should have at least 1 character")
	}
	if max > 0 && utf8.RuneCountInString(text) > max {
		b.Reject(key, "string_too_long", fmt.Sprintf("String should have at most %d characters", max))
	}
	return &text
}

func openRetrieval(b *httpserver.OpenBody) object {
	const key = "retrieval_model"
	v := openSetting(b, key)
	if v == nil {
		return nil
	}
	invalid := func(field string) { b.RejectAt([]any{key, field}, "value_error", "Invalid retrieval setting") }
	switch domain.Text(v["search_method"]) {
	case "semantic_search", "full_text_search", "keyword_search", "hybrid_search":
	default:
		invalid("search_method")
	}
	for _, k := range []string{"reranking_enable", "score_threshold_enabled"} {
		switch strings.ToLower(fmt.Sprint(v[k])) {
		case "true", "1", "yes", "t", "on", "y":
			v[k] = true
		case "false", "0", "no", "f", "off", "n":
			v[k] = false
		default:
			invalid(k)
		}
	}
	if top, err := httpserver.OpenInteger(fmt.Sprint(v["top_k"])); err != nil {
		invalid("top_k")
	} else {
		v["top_k"] = top
	}
	if v["score_threshold"] != nil {
		threshold, err := strconv.ParseFloat(fmt.Sprint(v["score_threshold"]), 64)
		if err != nil || math.IsNaN(threshold) || math.IsInf(threshold, 0) {
			invalid("score_threshold")
		} else {
			v["score_threshold"] = threshold
		}
	}
	for _, k := range []string{"reranking_model", "weights", "metadata_filtering_conditions"} {
		if v[k] != nil && domain.Child(v[k]) == nil {
			invalid(k)
		}
	}
	if _, ok := v["reranking_mode"].(string); v["reranking_mode"] != nil && !ok {
		invalid("reranking_mode")
	}
	rerank := domain.Child(v["reranking_model"])
	for _, field := range []string{"reranking_provider_name", "reranking_model_name"} {
		if _, ok := rerank[field].(string); rerank[field] != nil && !ok {
			invalid("reranking_model")
		}
	}
	weights := domain.Child(v["weights"])
	switch weights["weight_type"] {
	case nil, "semantic_first", "keyword_first", "customized":
	default:
		invalid("weights")
	}
	for _, kind := range []string{"vector", "keyword"} {
		raw := weights[kind+"_setting"]
		if raw == nil {
			continue
		}
		setting := domain.Child(raw)
		number, err := strconv.ParseFloat(fmt.Sprint(setting[kind+"_weight"]), 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			invalid("weights")
			continue
		}
		setting[kind+"_weight"] = number
		if kind == "vector" {
			_, name := setting["embedding_model_name"].(string)
			_, provider := setting["embedding_provider_name"].(string)
			if !name || !provider {
				invalid("weights")
			}
		}
	}
	return v
}

func openMembers(b *httpserver.OpenBody) []domain.Member {
	const key = "partial_member_list"
	raw, _ := b.Take(key, false)
	if raw == nil {
		return nil
	}
	rows, ok := raw.([]any)
	if !ok {
		b.Reject(key, "list_type", "Input should be a valid list")
	}
	out := make([]domain.Member, 0, len(rows))
	for i, v := range rows {
		row := domain.Child(v)
		id := domain.Text(row["user_id"])
		if uuid.Validate(id) != nil {
			b.RejectAt([]any{key, i, "user_id"}, "value_error", "Value error, invalid uuid")
		}
		for k := range row {
			if k != "user_id" {
				b.RejectAt([]any{key, i, k}, "extra_forbidden", "Extra inputs are not permitted")
			}
		}
		out = append(out, domain.Member{ID: id})
	}
	return out
}

func readOpenDataset(w http.ResponseWriter, r *http.Request, create bool) (domain.DatasetChange, bool) {
	var d domain.DatasetChange
	name := "DatasetUpdatePayload"
	if create {
		name = "DatasetCreatePayload"
	}
	b, ok := httpserver.ReadOpenBody(w, r, name, maxBody)
	if !ok {
		return d, false
	}
	d.Name = openNonempty(b, "name", create, 40)
	d.Permission = openChoice(b, "permission", "only_me", "all_team_members", "partial_members")
	d.Retrieval = openRetrieval(b)
	if create {
		desc := b.StringDefault("description", "", 400)
		d.Description = &desc
		d.Provider = b.StringDefault("provider", "vendor", 0)
		if d.Provider != "vendor" && d.Provider != "external" {
			b.Reject("provider", "enum", "Input should be 'vendor' or 'external'")
		}
		d.Technique = openChoice(b, "indexing_technique", "high_quality", "economy")
		if m := b.String("embedding_model", false, 0); m != nil {
			d.Model = *m
		}
		if m := b.String("embedding_model_provider", false, 0); m != nil {
			d.ModelProvider = *m
		}
		if m := b.String("external_knowledge_api_id", false, 0); m != nil {
			d.ExternalAPI = *m
		}
		if m := b.String("external_knowledge_id", false, 0); m != nil {
			d.ExternalID = *m
		}
		if d.Provider == "external" && (d.ExternalAPI == "" || d.ExternalID == "") {
			b.RejectAt(nil, "value_error", "external_knowledge_api_id and external_knowledge_id are required for external datasets")
		}
	} else {
		d.Description = b.String("description", false, 400)
		if m := openNonempty(b, "external_knowledge_api_id", false, 0); m != nil {
			d.ExternalAPI = *m
		}
		if m := openNonempty(b, "external_knowledge_id", false, 0); m != nil {
			d.ExternalID = *m
		}
		d.Members = openMembers(b)
		d.Summary = openSetting(b, "summary_index_setting")
		d.Icon = openSetting(b, "icon_info")
		d.ExternalRetrieval = openSetting(b, "external_retrieval_model")
	}
	return d, b.Valid(w)
}
