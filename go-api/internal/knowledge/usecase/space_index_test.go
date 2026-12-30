package usecase

import (
	"context"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type indexClient struct {
	run      func(context.Context, string, domain.SpaceRequest) (*domain.SpaceIndexResult, error)
	closes   int
	closeErr error
}

func (c *indexClient) Execute(ctx context.Context, name string, r domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
	return c.run(ctx, name, r)
}
func (c *indexClient) Close() error { c.closes++; return c.closeErr }
func (c *indexClient) open(context.Context, domain.SpaceIndex, bool) (domain.SpaceIndexClient, error) {
	return c, nil
}
func hit(id string, v float64) domain.SpaceMatch { return domain.SpaceMatch{ID: id, Score: &v} }

func TestSpaceIndexFanout(t *testing.T) {
	c := new(indexClient)
	svc := Service{OpenIndex: c.open}
	r := domain.SpaceRequest{Scope: domain.SpaceIndex{Kind: "dense", Dimension: 2}, Operation: "search", Limit: 2}
	for i := range domain.SpaceWindow*2 + 3 {
		r.IDs = append(r.IDs, fmt.Sprint(i))
	}
	names := r.Scope.Collections(false)
	var deadline time.Time
	var sizes []int
	c.run = func(ctx context.Context, name string, w domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
		until, ok := ctx.Deadline()
		if !ok || time.Until(until) > 50*time.Second || !deadline.IsZero() && !until.Equal(deadline) {
			t.Fatal("deadline")
		}
		deadline = until
		sizes = append(sizes, len(w.IDs))
		ids := w.IDs
		if name == names[0] {
			return &domain.SpaceIndexResult{Matches: []domain.SpaceMatch{hit(ids[0], .4), hit(ids[2], .5)}}, nil
		}
		return &domain.SpaceIndexResult{Matches: []domain.SpaceMatch{hit(ids[1], .9), hit(ids[0], .9)}}, nil
	}
	ctx := t.Context()
	res, err := svc.SpaceIndex(ctx, r, time.Now().Add(time.Hour).UnixMilli())
	if err != nil || len(res.Batches) != 3 || len(res.Matches) != 0 || !slices.Equal(sizes, []int{2048, 2048, 2048, 2048, 3, 3}) || c.closes != 1 {
		t.Fatal(err, res, sizes, c.closes)
	}
	for i, b := range res.Batches {
		ids := r.IDs[i*domain.SpaceWindow:]
		if len(b) != 2 || b[0].ID != ids[0] || b[1].ID != ids[1] || *b[0].Score != .9 {
			t.Fatal(b)
		}
	}
	for _, bad := range []domain.SpaceMatch{hit("outside", 1), hit("4096", math.NaN()), {ID: "4096"}} {
		c.run = func(_ context.Context, _ string, w domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
			h := hit(w.IDs[0], .5)
			if len(w.IDs) < domain.SpaceWindow {
				h = bad
			}
			return &domain.SpaceIndexResult{Matches: []domain.SpaceMatch{h}}, nil
		}
		if res, err = svc.SpaceIndex(ctx, r, 0); err == nil || res.Batches != nil {
			t.Fatal("partial response", res, err)
		}
	}
}

func TestSpaceIndexResults(t *testing.T) {
	ctx := t.Context()
	c := new(indexClient)
	svc := Service{OpenIndex: c.open}
	r := domain.SpaceRequest{Scope: domain.SpaceIndex{IndexVersion: "database-fts@2"}, Operation: "search", IDs: []string{"x", "y"}, Limit: 2}
	if _, err := svc.SpaceIndex(ctx, r, 1); err != context.DeadlineExceeded || c.closes != 0 {
		t.Fatal(err)
	}
	c.run = func(context.Context, string, domain.SpaceRequest) (*domain.SpaceIndexResult, error) { return nil, nil }
	if _, err := svc.SpaceIndex(ctx, r, 0); err == nil {
		t.Fatal("missing index")
	}
	for _, hits := range [][]domain.SpaceMatch{{{ID: "x"}, hit("y", 1)}, {hit("x", 1), hit("x", 2)}, {{ID: "bad"}}} {
		c.run = func(context.Context, string, domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
			return &domain.SpaceIndexResult{Matches: hits}, nil
		}
		if _, err := svc.SpaceIndex(ctx, r, 0); err == nil {
			t.Fatal("bad readback", hits)
		}
	}
	c.run = func(context.Context, string, domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
		return &domain.SpaceIndexResult{Matches: []domain.SpaceMatch{{ID: "x"}}}, nil
	}
	if res, err := svc.SpaceIndex(ctx, r, 0); err != nil || len(res.Matches) != 1 {
		t.Fatal(err)
	}
	c.closeErr = domain.ErrVectorStore
	if res, err := svc.SpaceIndex(ctx, r, 0); err == nil || res.Matches != nil {
		t.Fatal("failed close")
	}
	c.closeErr = nil
	r.Operation = "get"
	c.run = func(context.Context, string, domain.SpaceRequest) (*domain.SpaceIndexResult, error) {
		return &domain.SpaceIndexResult{Points: []domain.SpacePoint{{ID: "x"}}}, nil
	}
	if _, err := svc.SpaceIndex(ctx, r, 0); err == nil {
		t.Fatal("invalid checksum")
	}
}
