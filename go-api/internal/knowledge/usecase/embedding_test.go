package usecase

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/redis/go-redis/v9"
)

type vectorModel struct {
	calls [][]string
	bad   any
}

func (*vectorModel) Schema(context.Context, provider.Model) (domain.Object, error) {
	return domain.Object{"model_properties": domain.Object{"max_chunks": 2}}, nil
}
func (*vectorModel) EmbedFiles(context.Context, provider.Model, []domain.Object, string) (domain.Object, error) {
	return nil, domain.ErrEmbedding
}
func (p *vectorModel) Embed(ctx context.Context, m provider.Model, texts []string, kind string) (domain.Object, error) {
	p.calls = append(p.calls, texts)
	if p.bad != nil {
		return domain.Object{"embeddings": p.bad}, nil
	}
	vectors := make([][]float64, len(texts))
	for i, key := range texts {
		vectors[i] = []float64{0, 3}
		if key == "a" {
			vectors[i] = []float64{3, 4}
		}
		if kind == "query" {
			vectors[i] = []float64{7, 0}
		}
	}
	return domain.Object{"embeddings": vectors}, nil
}

func TestEmbeddingOrderCacheAndRejection(t *testing.T) {
	ctx := t.Context()
	redisDB := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: redisDB.Addr()})
	defer func() { _ = cache.Close() }()
	store := &repo.Store{Pool: pgtest.Open(t), Cache: cache}
	p := &vectorModel{}
	s := &Service{Store: store, Embedding: p}
	m := provider.Model{Dispatch: provider.Dispatch{Tenant: "one", ID: provider.ID{Plugin: "test/test", Name: "test"}}, Type: "text-embedding", Name: "tiny"}
	for _, bad := range []any{[][]float64{{1}}, [][]float64{{0, 0}, {1, 2}}, [][]float64{{1, 2}, {1}}, []any{[]any{1, nil}, []any{1, 2}}} {
		p.bad = bad
		if _, err := s.embed(ctx, m, "document", []string{"a", "b"}, nil); !errors.Is(err, domain.ErrEmbedding) {
			t.Fatal(err, bad)
		}
	}
	p.bad = nil
	p.calls = nil
	v, err := s.embed(ctx, m, "document", []string{"a", "b", "a", "c"}, nil)
	if err != nil || !reflect.DeepEqual(v, [][]float64{{.6, .8}, {0, 1}, {.6, .8}, {0, 1}}) || !reflect.DeepEqual(p.calls, [][]string{{"a", "b"}, {"c"}}) {
		t.Fatal(v, p.calls, err)
	}
	v, err = s.embed(ctx, m, "document", []string{"d", "a", "e", "b"}, nil)
	if err != nil || !reflect.DeepEqual(v, [][]float64{{0, 1}, {.6, .8}, {0, 1}, {0, 1}}) || len(p.calls) != 3 || !reflect.DeepEqual(p.calls[2], []string{"d", "e"}) {
		t.Fatal(v, p.calls, err)
	}
	m.Tenant = "two"
	if _, err = s.embed(ctx, m, "document", []string{"a"}, nil); err != nil || len(p.calls) != 4 {
		t.Fatal(p.calls, err)
	}
	for i, minutes := range []int{0, 9, 9, 11} {
		redisDB.FastForward(time.Duration(minutes) * time.Minute)
		v, err = s.embed(ctx, m, "query", []string{"a"}, nil)
		if err != nil || !reflect.DeepEqual(v, [][]float64{{1, 0}}) || len(p.calls) != []int{5, 5, 5, 6}[i] {
			t.Fatal(i, v, err, p.calls)
		}
	}
	m.Tenant = "one"
	if _, err = s.embed(ctx, m, "query", []string{"a"}, nil); err != nil || len(p.calls) != 7 {
		t.Fatal(p.calls, err)
	}
}
