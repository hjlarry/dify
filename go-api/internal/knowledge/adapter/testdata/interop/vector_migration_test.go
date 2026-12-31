package interop

import (
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func exerciseMigration(t *testing.T, store domain.MigrationIndex, k domain.Index) {
	t.Helper()
	ctx := t.Context()
	k.Collection = "RebuiltCollection"
	if k.Backend == "upstash" {
		// The legacy adapter uses the same namespace for all collections.
		k.Dataset = uuid.NewString()
	}
	points := make([]domain.Point, 258)
	ids := make([]string, len(points))
	for i := range points {
		ids[i] = uuid.NewString()
		points[i] = domain.Point{VectorMetadata: domain.VectorMetadata{Node: ids[i], Document: k.Dataset, Dataset: k.Dataset}, Vector: []float64{1, 0}, Content: "current"}
	}
	stale := points[len(points)-1]
	stale.Vector = []float64{0, 1}
	stale.Content = "stale"
	points[len(points)-1] = stale
	if err := store.StageMigrationPoints(ctx, k, points); err != nil {
		t.Fatal("migration setup", err)
	}
	foreign := k
	foreign.Dataset = other
	p := stale
	p.Dataset = other
	p.Node = uuid.NewString()
	p.Content = "unrelated"
	if err := store.Upsert(ctx, foreign, []domain.Point{p}); err != nil {
		t.Fatal("other dataset", err)
	}
	keep := ids[: len(ids)-1 : len(ids)-1]
	if err := store.VerifyAndPrune(ctx, k, append(keep, uuid.NewString())); err == nil {
		t.Fatal("incomplete migration accepted")
	}
	// The ANN result is approximate. Confirm exact point IDs with each
	// backend's full scan, including the last page and a foreign dataset.
	verify := func(target domain.Index, want []string) {
		t.Helper()
		if err := store.VerifyAndPrune(ctx, target, want); err != nil {
			t.Fatal("verify and prune", target.Dataset, len(want), err)
		}
	}
	verify(k, ids)
	for range 2 {
		verify(k, keep)
		if err := store.VerifyAndPrune(ctx, k, ids); err == nil {
			t.Fatal("stale point remains")
		}
		verify(foreign, []string{p.Node})
	}
	if err := store.VerifyAndPrune(ctx, foreign, nil); err != nil {
		t.Fatal("empty dataset", err)
	}
	if err := store.VerifyAndPrune(ctx, foreign, []string{p.Node}); err == nil {
		t.Fatal("empty dataset still has a point")
	}
	verify(k, keep)
	if k.Backend == "upstash" {
		verify(k, nil)
	}
}
