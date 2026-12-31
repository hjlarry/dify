package repo

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) AccountTour(ctx context.Context, sc domain.ConsoleSubject, rollout domain.TourRollout) (domain.TourState, error) {
	q := sqlc.New(s.pool)
	if start := rollout.StartedAt; start != nil {
		if err := q.InitializeAccountTour(ctx, sqlc.InitializeAccountTourParams{
			AccountID: sc.AccountID, WorkspaceID: sc.ID, Cloud: rollout.Cloud, StartedAt: pgtype.Timestamp{Time: start.UTC(), Valid: true},
		}); err != nil {
			return domain.TourState{}, err
		}
	}
	row, err := q.AccountTour(ctx, sc.AccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TourState{}, nil
	}
	if err != nil {
		return domain.TourState{}, err
	}
	return decodeTour(row)
}

func (s *Store) PatchAccountTour(ctx context.Context, sc domain.ConsoleSubject, patch domain.TourPatch) (domain.TourState, error) {
	var state domain.TourState
	if !patch.Valid() {
		return state, domain.Reject(422, "invalid_param", "Invalid request parameters.")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return state, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New(tx)
	if err = q.EnsureManualTour(ctx, sc.AccountID); err != nil {
		return state, err
	}
	row, err := q.LockAccountTour(ctx, sc.AccountID)
	if err != nil {
		return state, err
	}
	state, err = decodeTour(row)
	if err != nil {
		return state, err
	}
	old := state
	state.Apply(patch, sc.ID)
	if state.Skipped != old.Skipped || !slices.Equal(state.Completed, old.Completed) || !slices.Equal(state.Enabled, old.Enabled) || !slices.Equal(state.Disabled, old.Disabled) {
		completed, _ := json.Marshal(state.Completed)
		enabled, _ := json.Marshal(state.Enabled)
		disabled, _ := json.Marshal(state.Disabled)
		at, err := q.UpdateAccountTour(ctx, sqlc.UpdateAccountTourParams{AccountID: sc.AccountID, Skipped: state.Skipped, Completed: completed, Enabled: enabled, Disabled: disabled})
		if err != nil {
			return state, err
		}
		updated := naiveTimestamp(at.Time)
		state.UpdatedAt = &updated
	}
	return state, tx.Commit(ctx)
}

func decodeTour(row sqlc.AccountStepByStepTourState) (domain.TourState, error) {
	updated := naiveTimestamp(row.UpdatedAt.Time)
	state := domain.TourState{Skipped: row.Skipped, UpdatedAt: &updated}
	if row.FirstWorkspaceID.Valid {
		id := row.FirstWorkspaceID.String()
		state.FirstWorkspace = &id
	}
	if err := json.Unmarshal(row.CompletedTaskIds, &state.Completed); err != nil {
		return state, err
	}
	if err := json.Unmarshal(row.ManuallyEnabledWorkspaceIds, &state.Enabled); err != nil {
		return state, err
	}
	if err := json.Unmarshal(row.ManuallyDisabledWorkspaceIds, &state.Disabled); err != nil {
		return state, err
	}
	return state, nil
}

// The release stores a naive UTC datetime and serializes its nonzero
// fractional part to six digits.
func naiveTimestamp(t time.Time) string {
	layout := "2006-01-02T15:04:05"
	if t.Nanosecond() != 0 {
		layout += ".000000"
	}
	return t.UTC().Format(layout)
}
