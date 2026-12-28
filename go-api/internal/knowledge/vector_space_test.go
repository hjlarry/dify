package knowledge_test

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestProjectedVectorUsage(t *testing.T) {
	text := "parent"
	input := []domain.IndexChunk{{SegmentInput: domain.SegmentInput{Content: &text}, Children: []string{" ", "first", "second"}}}
	n, sample := domain.VectorWorkload("hierarchical_model", true, input)
	if n != 3 || sample != "first" {
		t.Fatal(n, sample)
	}
	if n, sample = domain.VectorWorkload("qa_model", true, input); n != 1 || sample != text {
		t.Fatal(n, sample)
	}
	limit, err := domain.VectorThreshold("", "professional")
	if err != nil || limit != 6400<<20 {
		t.Fatal(limit, err)
	}
	for _, cfg := range []string{"team:1", "team:1,sandbox:1,professional:0", "team:1,team:2,sandbox:1,professional:2"} {
		if _, err = domain.VectorThreshold(cfg, "team"); err == nil {
			t.Fatal(cfg)
		}
	}
	b, err := domain.NewVectorBudget(0.5000001, 5, limit, 3, 1024)
	if err != nil || b.Estimate != 3*(2*4*1024+3584) || b.Current != 524289 {
		t.Fatal(b, err)
	}
	for _, usage := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err = domain.NewVectorBudget(usage, 10, limit, 3, 1024); err == nil {
			t.Fatal(usage)
		}
	}
}
func TestConcurrentVectorReservation(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	key := "tenant:" + c.Tenant + ":vector_space_estimate_watermark"
	store := c.svc.Store
	seed := `{"projected_usage_bytes":524288, "document_ids":["previous"]}`
	if err := c.Storage.Redis.Set(ctx, key, seed, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	budget := domain.VectorBudget{Current: 3, Estimate: 524288, Threshold: 1 << 20, PlanLimitMB: 5}
	type attempt struct {
		id  string
		err error
	}
	results := make(chan attempt, 12)
	for range 12 {
		go func() {
			id := uuid.NewString()
			results <- attempt{id, store.ReserveVectorSpace(ctx, c.Tenant, id, budget)}
		}()
	}
	var accepted []string
	var reason domain.VectorLimit
	for range 12 {
		got := <-results
		if got.err == nil {
			accepted = append(accepted, got.id)
			continue
		}
		if !errors.As(got.err, &reason) || reason.Estimated != 2 || reason.Limit != 5 {
			t.Fatal(got.err)
		}
	}
	if len(accepted) != 1 {
		t.Fatal(accepted)
	}
	if err := store.ReserveVectorSpace(ctx, c.Tenant, accepted[0], budget); err != nil {
		t.Fatal("retry", err)
	}
	var state struct {
		IDs   []string `json:"document_ids"`
		Usage int64    `json:"projected_usage_bytes"`
	}
	raw, err := c.Storage.Redis.Get(ctx, key).Bytes()
	if err != nil || json.Unmarshal(raw, &state) != nil || len(state.IDs) != 2 || state.Usage != 1<<20 || c.Storage.Redis.TTL(ctx, key).Val() != 30*time.Minute {
		t.Fatal("watermark", state, err)
	}
	if err = c.Storage.Redis.Set(ctx, key, `{"document_ids":[]}`, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if err = store.ReserveVectorSpace(ctx, c.Tenant, "new", budget); !errors.Is(err, domain.ErrVectorReservation) {
		t.Fatal("invalid state was ignored")
	}
	api := c.key()
	ds := c.economy(api, "space")
	doc := c.createText(api, ds, "doc", "sample", nil)
	pgtest.Exec(t, c.Storage.PG, `UPDATE documents SET indexing_status='error',error=$1 WHERE id=$2`, reason.Error(), doc)
	status := c.JSON("GET", "datasets/"+ds+"/documents/"+doc+"/indexing-status", nil, 200)
	if status["error_code"] != "vector_space_estimate_exceeded" || status["estimated_vector_space_mb"] != float64(2) || status["vector_space_limit_mb"] != float64(5) {
		t.Fatal(status)
	}
}
