package repo

import (
	"context"
	"encoding/binary"
	"math"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

const queryTTL = 10 * time.Minute

func (s *Store) CachedEmbeddings(ctx context.Context, c domain.EmbeddingCache, keys []string) (map[string][]float64, error) {
	out := make(map[string][]float64, len(keys))
	if c.Tenant == "" || c.Provider == "" || c.Model == "" || c.Query && len(keys) != 1 {
		return nil, domain.ErrEmbedding
	}
	if c.Query {
		if s.Cache != nil {
			data, err := s.Cache.GetEx(ctx, s.cacheKey("knowledge:query:"+c.Hash(keys[0])), queryTTL).Bytes()
			if v := cachedVector(data); err == nil && v != nil {
				out[keys[0]] = v
			}
		}
		return out, nil
	}
	hashes := make([]string, len(keys))
	original := make(map[string]string, len(keys))
	for i, key := range keys {
		hashes[i] = c.Hash(key)
		original[hashes[i]] = key
	}
	rows, err := sqlc.New(s.Pool).CachedEmbeddings(ctx, sqlc.CachedEmbeddingsParams{Provider: c.Provider, Model: c.Model, Hashes: hashes})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if v := cachedVector(r.Embedding); v != nil {
			out[original[r.Hash]] = v
		}
	}
	return out, nil
}

// The scoped keys use packed float64 values. Never deserialize a legacy
// Python object from an embedding cache.
func cachedVector(data []byte) []float64 {
	if len(data)%8 != 0 {
		return nil
	}
	v := make([]float64, len(data)/8)
	for i := range v {
		v[i] = math.Float64frombits(binary.LittleEndian.Uint64(data[i*8:]))
	}
	if domain.NormalizeVector(v) != nil {
		return nil
	}
	return v
}

func (s *Store) SaveEmbeddings(ctx context.Context, c domain.EmbeddingCache, keys []string, vectors [][]float64) error {
	if c.Tenant == "" || c.Provider == "" || c.Model == "" || len(keys) != len(vectors) || c.Query && len(keys) != 1 {
		return domain.ErrEmbedding
	}
	args := sqlc.SaveEmbeddingsParams{Provider: c.Provider, Model: c.Model}
	for i, v := range vectors {
		b := make([]byte, len(v)*8)
		for n, x := range v {
			binary.LittleEndian.PutUint64(b[n*8:], math.Float64bits(x))
		}
		args.Hashes = append(args.Hashes, c.Hash(keys[i]))
		args.Vectors = append(args.Vectors, b)
	}
	if c.Query {
		if s.Cache != nil {
			_ = s.Cache.Set(ctx, s.cacheKey("knowledge:query:"+args.Hashes[0]), args.Vectors[0], queryTTL).Err()
		}
		return ctx.Err()
	}
	return sqlc.New(s.Pool).SaveEmbeddings(ctx, args)
}
