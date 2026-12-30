package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type spaceWeaviate struct{ vectorHTTP }

func (v Weaviate) SpaceClient() (domain.SpaceIndexClient, error) {
	if v.Endpoint.URL != "" && !strings.Contains(v.Endpoint.URL, "://") {
		v.Endpoint.URL = "http://" + v.Endpoint.URL
	}
	h, err := v.client()
	if err != nil {
		return nil, err
	}
	return spaceWeaviate{h}, nil
}
func (spaceWeaviate) Close() error { return nil }

type spaceClass struct {
	Class, Description, Vectorizer string
	VectorConfig                   fields
	VectorIndexConfig              struct{ Distance string }
	MultiTenancyConfig             struct{ Enabled bool }
	ReplicationConfig              struct{ Factor int }
	Properties                     []struct {
		Name, Tokenization string
		DataType           []string
	}
}

func classSpec(s domain.SpaceIndex) (string, map[string]string) {
	if !s.Text() {
		return fmt.Sprintf("KnowledgeFS v1; dimension=%d; metric=cosine", s.Dimension), nil
	}
	if s.Raw() {
		return "KnowledgeFS full-text v2 (word, gse_ch)", map[string]string{"text": "word", "text_zh": "gse_ch"}
	}
	return "KnowledgeFS full-text v1; whitespace tokens; BM25", map[string]string{"text": "whitespace"}
}

func spaceClassBody(name string, s domain.SpaceIndex) fields {
	description, tokens := classSpec(s)
	props := []fields{}
	for _, key := range []string{"text", "text_zh", "generation_id", "content_hash"} {
		tok := tokens[key]
		if key == "generation_id" || key == "content_hash" {
			tok = "field"
		}
		if tok != "" {
			props = append(props, fields{"name": key, "dataType": []string{"text"}, "tokenization": tok})
		}
	}
	body := fields{"class": name, "description": description, "properties": props, "vectorizer": "none", "vectorIndexType": "hnsw", "vectorIndexConfig": fields{"distance": "cosine"}}
	if s.Text() {
		body["vectorIndexConfig"] = fields{"skip": true}
		body["invertedIndexConfig"] = fields{"stopwords": fields{"preset": "none"}}
	}
	return body
}

func (info spaceClass) valid(name string, s domain.SpaceIndex) bool {
	desc, tokens := classSpec(s)
	if info.Class != name || info.Description != desc || info.MultiTenancyConfig.Enabled {
		return false
	}
	props := map[string]string{}
	for _, p := range info.Properties {
		if slices.Equal(p.DataType, []string{"text"}) {
			props[p.Name] = p.Tokenization
		}
	}
	if !s.Text() {
		_, gen := props["generation_id"]
		_, hash := props["content_hash"]
		return gen && hash && info.Vectorizer == "none" && len(info.VectorConfig) == 0 && info.VectorIndexConfig.Distance == "cosine"
	}
	for k, v := range tokens {
		if props[k] != v {
			return false
		}
	}
	return true
}

func (w spaceWeaviate) Execute(ctx context.Context, name string, r domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
	if name == "" {
		return nil, domain.ErrVectorRoute
	}
	name = strings.ToUpper(name[:1]) + name[1:]
	if !weaviateName.MatchString(name) {
		return nil, domain.ErrVectorRoute
	}
	path := "/v1/schema/" + name
	var schema spaceClass
	err := w.request(ctx, "GET", path, nil, &schema)
	if errors.Is(err, errNoCollection) {
		if r.Operation != "upsert" {
			return nil, nil
		}
		_ = w.request(ctx, "POST", "/v1/schema", spaceClassBody(name, r.Scope), nil)
		err = w.request(ctx, "GET", path, nil, &schema)
	}
	if err != nil || !schema.valid(name, r.Scope) {
		return nil, domain.ErrVectorStore
	}
	c := weaviateClass{vectorHTTP: w.vectorHTTP, class: name}
	switch r.Operation {
	case "upsert":
		return &domain.SpaceIndexResult{}, c.writeSpace(ctx, r)
	case "delete":
		match := fields{"class": name, "where": fields{"path": []string{"id"}, "operator": "ContainsAny", "valueTextArray": r.IDs}}
		var deleted struct{ Results *struct{ Failed *int } }
		err = w.request(ctx, "DELETE", "/v1/batch/objects?consistency_level=ALL", fields{"match": match, "output": "minimal", "dryRun": false}, &deleted)
		if err != nil || deleted.Results == nil || deleted.Results.Failed == nil || *deleted.Results.Failed != 0 {
			return nil, domain.ErrVectorStore
		}
	}
	return c.readSpace(ctx, r, schema.ReplicationConfig.Factor > 1)
}

func (c weaviateClass) writeSpace(ctx context.Context, r domain.SpaceRequest) error {
	rows := make([]fields, 0, len(r.Points))
	ids := map[string]bool{}
	for _, p := range r.Points {
		props := fields{"generation_id": p.Generation, "content_hash": p.Hash}
		row := fields{"id": p.ID, "class": c.class, "properties": props}
		if r.Scope.Text() {
			props["text"] = p.Text
			if r.Scope.Raw() {
				props["text_zh"] = p.Text
			}
		} else {
			row["vector"] = p.Vector
		}
		rows = append(rows, row)
		ids[p.ID] = true
	}
	var acks []struct {
		ID     string
		Result struct {
			Status string
			Errors *struct{}
		}
	}
	err := c.request(ctx, "POST", "/v1/batch/objects?consistency_level=ALL", fields{"objects": rows}, &acks)
	if err != nil || len(acks) != len(rows) {
		return domain.ErrVectorStore
	}
	for _, a := range acks {
		if a.Result.Status != "SUCCESS" || a.Result.Errors != nil || !ids[a.ID] {
			return domain.ErrVectorStore
		}
		delete(ids, a.ID)
	}
	return nil
}

var chineseTerm = regexp.MustCompile(`[\x{3400}-\x{9fff}\x{f900}-\x{faff}\x{20000}-\x{323af}]`)
var latinTerm = regexp.MustCompile(`[a-zA-Z0-9]`)

func spaceBM25(r domain.SpaceRequest) string {
	props := `["text"]`
	op := "operator:And"
	if r.Scope.Raw() {
		op = "operator:Or,minimumOrTokensMatch:1"
		if chineseTerm.MatchString(r.Query) {
			props = `["text_zh"]`
			if latinTerm.MatchString(r.Query) {
				props = `["text","text_zh"]`
				op = "operator:And"
			}
		}
	}
	q, _ := json.Marshal(r.Query)
	return ",bm25:{properties:" + props + ",query:" + string(q) + ",searchOperator:{" + op + "}}"
}

type spaceClassRow struct {
	Generation string `json:"generation_id"`
	Hash       string `json:"content_hash"`
	Text       string
	Chinese    string `json:"text_zh"`
	Extra      struct {
		ID       string
		Vector   []float64
		Distance *float64
		Score    json.Number
	} `json:"_additional"`
}

func (c weaviateClass) readSpace(ctx context.Context, r domain.SpaceRequest, replicated bool) (*domain.SpaceIndexResult, error) {
	args := whereIDs("id", r.IDs)
	// Weaviate only declares this GraphQL argument on replicated classes.
	if replicated {
		args += ",consistencyLevel:ALL"
	}
	props, extra := "", "id"
	switch r.Operation {
	case "delete":
		args += ",limit:1"
	case "get":
		args += fmt.Sprintf(",limit:%d", len(r.IDs))
		props = "generation_id content_hash"
		if r.Scope.Text() {
			props += " text"
			if r.Scope.Raw() {
				props += " text_zh"
			}
		} else {
			extra += " vector"
		}
	case "search":
		args += fmt.Sprintf(",limit:%d", r.Limit)
		if r.Scope.Text() {
			args += spaceBM25(r)
			extra += " score"
		} else {
			v, err := json.Marshal(r.Vector)
			if err != nil {
				return nil, domain.ErrVectorStore
			}
			args += ",nearVector:{vector:" + string(v) + "}"
			extra += " distance"
		}
	default:
		return nil, domain.ErrVectorRoute
	}
	query := "{Get{" + c.class + "(" + args + "){" + props + " _additional{" + extra + "}}}}"
	rows, err := weaviateGet[spaceClassRow](ctx, c, query)
	if err != nil || rows == nil {
		return nil, domain.ErrVectorStore
	}
	out := &domain.SpaceIndexResult{}
	for _, row := range rows {
		switch r.Operation {
		case "delete":
			return nil, domain.ErrVectorStore
		case "get":
			if r.Scope.Raw() && row.Text != row.Chinese {
				return nil, domain.ErrVectorStore
			}
			out.Points = append(out.Points, domain.SpacePoint{ID: row.Extra.ID, Hash: row.Hash, Generation: row.Generation, Text: row.Text, Vector: row.Extra.Vector})
		case "search":
			hit := domain.SpaceMatch{ID: row.Extra.ID}
			if !r.Scope.Text() {
				if row.Extra.Distance == nil {
					return nil, domain.ErrVectorStore
				}
				score := 1 - *row.Extra.Distance
				hit.Score = &score
			} else if row.Extra.Score != "" {
				score, err := row.Extra.Score.Float64()
				if err != nil {
					return nil, domain.ErrVectorStore
				}
				hit.Score = &score
			}
			out.Matches = append(out.Matches, hit)
		}
	}
	return out, nil
}
