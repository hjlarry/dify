package repo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

// This representation and lock key are shared with the 1.21.1 Cloud
// indexing worker. A retry of an admitted document consumes no extra space.
func (s *Store) ReserveVectorSpace(ctx context.Context, tenant, document string, b domain.VectorBudget) error {
	key := s.cacheKey("tenant:" + tenant + ":vector_space_estimate_watermark")
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var lease *db.Lease
	for {
		var err error
		lease, err = db.TryLease(wait, s.Cache, key+":lock", 5*time.Second)
		if err != nil {
			return domain.ErrVectorReservation
		}
		if lease != nil {
			break
		}
		select {
		case <-wait.Done():
			return domain.ErrVectorReservation
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer lease.Release()
	var state struct {
		Usage *int64   `json:"projected_usage_bytes"`
		IDs   []string `json:"document_ids"`
	}
	var previous int64
	raw, err := s.Cache.Get(lease.Context, key).Bytes()
	if err == nil {
		if json.Unmarshal(raw, &state) != nil || state.Usage == nil || *state.Usage < 0 || state.IDs == nil {
			return domain.ErrVectorReservation
		}
		previous = *state.Usage
	} else if !errors.Is(err, redis.Nil) {
		return domain.ErrVectorReservation
	}
	known := slices.Contains(state.IDs, document)
	projected, err := b.Project(previous, known)
	if err != nil {
		return err
	}
	if !known {
		state.IDs = append(state.IDs, document)
		slices.Sort(state.IDs)
	}
	state.Usage = &projected
	payload, err := json.Marshal(state)
	if err != nil || !lease.Renew() || s.Cache.Set(lease.Context, key, payload, 30*time.Minute).Err() != nil {
		return domain.ErrVectorReservation
	}
	return nil
}
