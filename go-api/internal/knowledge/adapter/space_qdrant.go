package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

const spacePointID = "knowledgefs_point_id"

type spaceQdrantSchema struct {
	Config struct {
		Params struct {
			Vectors map[string]json.RawMessage `json:"vectors"`
			Sparse  fields                     `json:"sparse_vectors"`
		} `json:"params"`
	} `json:"config"`
	Count  *int64 `json:"points_count"`
	Fields map[string]struct {
		Type   string `json:"data_type"`
		Params fields `json:"params"`
	} `json:"payload_schema"`
}

func (c qdrantCollection) spaceSchema(ctx context.Context) (*spaceQdrantSchema, error) {
	var info spaceQdrantSchema
	err := c.call(ctx, "GET", "", nil, &info)
	if errors.Is(err, errNoCollection) {
		return nil, nil
	}
	if err != nil || info.Config.Params.Vectors == nil {
		return nil, domain.ErrVectorStore
	}
	return &info, nil
}

func (c qdrantCollection) addSpaceIndex(ctx context.Context, field string, schema any) error {
	return c.call(ctx, "PUT", "/index?wait=true", fields{"field_name": field, "field_schema": schema}, nil)
}

func (c qdrantCollection) addKeyword(ctx context.Context, key string) error {
	if err := c.addSpaceIndex(ctx, key, "keyword"); err != nil {
		// A concurrent writer can finish creation between discovery and PUT.
		info, e := c.spaceSchema(ctx)
		if e != nil || info == nil || info.Fields[key].Type != "keyword" {
			return err
		}
	}
	return nil
}

func initSpaceSchema(s domain.SpaceIndex) fields {
	if !s.Text() {
		return fields{"vectors": fields{"size": s.Dimension, "distance": "Cosine"}}
	}
	config := fields{"vectors": fields{}}
	if !s.Raw() {
		config["sparse_vectors"] = fields{"lexical": fields{}}
	}
	return config
}

func (c qdrantCollection) prepareSpace(ctx context.Context, cache *redis.Client, prefix, name string, r domain.SpaceRequest) (*spaceQdrantSchema, error) {
	info, err := c.spaceSchema(ctx)
	write := r.Operation == "upsert"
	if err != nil || info == nil && !write {
		return info, err
	}
	if c.tidb && write && (info == nil || info.Count != nil && *info.Count == 0 && info.Fields[spacePointID].Type == "") {
		key := "knowledge_fs:vector_init:" + r.Scope.Tenant + ":" + name
		if prefix != "" {
			key = prefix + ":" + key
		}
		lease, err := db.TryLease(ctx, cache, key, 360*time.Second)
		if err != nil {
			return nil, domain.ErrVectorStore
		}
		if lease == nil {
			return nil, domain.ErrVectorPending
		}
		defer lease.Release()
		ctx = lease.Context
		if info, err = c.spaceSchema(ctx); err != nil {
			return nil, err
		}
	}
	if info == nil {
		// A lost acknowledgement or a racing creator is safe only after a
		// successful readback of the scoped collection and its complete schema.
		_ = c.call(ctx, "PUT", "", initSpaceSchema(r.Scope), nil)
		info, err = c.spaceSchema(ctx)
		if err != nil || info == nil {
			return nil, domain.ErrVectorStore
		}
	}
	if r.Scope.Text() {
		return c.prepareSpaceText(ctx, r, info)
	}
	params := info.Config.Params.Vectors
	var size int
	var distance string
	if json.Unmarshal(params["size"], &size) != nil || size != r.Scope.Dimension || json.Unmarshal(params["distance"], &distance) != nil || distance != "Cosine" {
		return nil, domain.ErrVectorStore
	}
	if c.tidb && (write || r.Operation == "search") {
		field, exists := info.Fields[spacePointID]
		if exists && field.Type != "keyword" {
			return nil, domain.ErrVectorStore
		}
		// Index a new or empty collection only. Older vectors have no ID
		// payload and would become invisible under an indexed selector.
		if write && !exists && info.Count != nil && *info.Count == 0 {
			if err = c.addKeyword(ctx, spacePointID); err != nil {
				return nil, err
			}
		}
	}
	return info, nil
}

func (c qdrantCollection) prepareSpaceText(ctx context.Context, r domain.SpaceRequest, info *spaceQdrantSchema) (*spaceQdrantSchema, error) {
	params := info.Config.Params
	if !r.Scope.Raw() {
		if _, ok := params.Sparse["lexical"]; !ok {
			return nil, domain.ErrVectorStore
		}
		if _, ok := info.Fields["terms"]; !ok && r.Operation == "upsert" {
			if err := c.addKeyword(ctx, "terms"); err != nil {
				return nil, err
			}
		}
		return info, nil
	}
	if len(params.Vectors) != 0 || len(params.Sparse) != 0 {
		return nil, domain.ErrVectorStore
	}
	if r.Operation != "search" && r.Operation != "upsert" {
		return info, nil
	}
	expected := fields{"type": "text", "tokenizer": "multilingual", "min_token_len": 1, "max_token_len": 128, "lowercase": true}
	if _, ok := info.Fields["text"]; !ok && r.Operation == "upsert" {
		if err := c.addSpaceIndex(ctx, "text", expected); err != nil {
			return nil, err
		}
		refreshed, err := c.spaceSchema(ctx)
		if err != nil || refreshed == nil {
			return nil, domain.ErrVectorStore
		}
		info = refreshed
	}
	idx := info.Fields["text"]
	a, _ := json.Marshal(idx.Params)
	b, _ := json.Marshal(expected)
	if idx.Type != "text" || string(a) != string(b) {
		return nil, domain.ErrVectorStore
	}
	return info, nil
}
