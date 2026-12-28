package usecase

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type EmbeddingClient interface {
	Schema(context.Context, provider.Model) (domain.Object, error)
	Embed(context.Context, provider.Model, []string, string) (domain.Object, error)
	EmbedFiles(context.Context, provider.Model, []domain.Object, string) (domain.Object, error)
}

type EmbeddingStore interface {
	CachedEmbeddings(context.Context, domain.EmbeddingCache, []string) (map[string][]float64, error)
	SaveEmbeddings(context.Context, domain.EmbeddingCache, []string, [][]float64) error
}

func (s *Service) embedBatch(ctx context.Context, m provider.Model, kind string, items []string, files bool) (domain.Object, error) {
	if !files {
		return s.Embedding.Embed(ctx, m, items, kind)
	}
	docs := make([]domain.Object, len(items))
	for i, id := range items {
		b, err := s.imageData(ctx, m.Tenant, id)
		if err != nil {
			return nil, err
		}
		docs[i] = domain.Object{"content": b, "content_type": "image", "file_id": id}
	}
	return s.Embedding.EmbedFiles(ctx, m, docs, kind)
}

func (s *Service) imageData(ctx context.Context, tenant, id string) (string, error) {
	u, err := s.Files.Store.Upload(ctx, tenant, id)
	if err != nil || u.Tenant != tenant || !strings.HasPrefix(u.Media, "image/") {
		return "", domain.ErrFile
	}
	b, err := s.Files.Bytes(ctx, u)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// Resolve the model and authorize any file IDs before using either cache.
// Keep positions, including repetitions, stable through batching and cache hits.
func (s *Service) embed(ctx context.Context, m provider.Model, kind string, texts, files []string) ([][]float64, error) {
	items, prefix := texts, "text:"
	if len(files) > 0 {
		items, prefix = files, "file:"
	}
	if len(items) == 0 || len(files) > 0 && len(texts) > 0 || kind != "document" && (kind != "query" || len(items) != 1) || m.Tenant == "" || m.Type != "text-embedding" {
		return nil, domain.ErrEmbedding
	}
	cache := domain.EmbeddingCache{Tenant: m.Tenant, Provider: m.ID.String(), Model: m.Name, Query: kind == "query"}
	keys := make([]string, len(items))
	for i, item := range items {
		keys[i] = prefix + item
	}
	known, err := s.Store.CachedEmbeddings(ctx, cache, keys)
	if err != nil {
		return nil, err
	}
	var pending, ids []string
	dim := 0
	for i, key := range keys {
		if v, ok := known[key]; ok {
			if len(v) > 0 {
				if dim != 0 && len(v) != dim {
					return nil, domain.ErrEmbedding
				}
				dim = len(v)
			}
			continue
		}
		known[key] = nil // already scheduled in this batch
		ids = append(ids, key)
		pending = append(pending, items[i])
	}
	if len(pending) > 0 && s.Embedding == nil {
		return nil, domain.ErrEmbedding
	}
	batch := 1
	if len(pending) > 1 {
		schema, err := s.Embedding.Schema(ctx, m)
		if err != nil {
			return nil, err
		}
		n, _ := strconv.Atoi(fmt.Sprint(domain.Child(schema["model_properties"])["max_chunks"]))
		if n > 0 {
			batch = min(n, 1000)
		}
		if len(files) > 0 {
			batch = min(batch, 8)
		}
	}
	for lo := 0; lo < len(pending); lo += batch {
		hi := min(lo+batch, len(pending))
		result, err := s.embedBatch(ctx, m, kind, pending[lo:hi], len(files) > 0)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(result["embeddings"])
		var vectors [][]float64
		if err != nil || bytes.Contains(data, []byte("null")) || json.Unmarshal(data, &vectors) != nil || len(vectors) != hi-lo {
			return nil, domain.ErrEmbedding
		}
		for i, v := range vectors {
			if dim != 0 && len(v) != dim || domain.NormalizeVector(v) != nil {
				return nil, domain.ErrEmbedding
			}
			dim = len(v)
			known[ids[lo+i]] = v
		}
		if err = s.Store.SaveEmbeddings(ctx, cache, ids[lo:hi], vectors); err != nil {
			return nil, err
		}
	}
	out := make([][]float64, len(keys))
	for i, key := range keys {
		out[i] = known[key]
	}
	return out, nil
}
