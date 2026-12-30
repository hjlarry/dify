package repo

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTourConcurrentUpdates(t *testing.T) {
	db := pgtest.Open(t)
	s := New(db, t.TempDir())
	ctx := t.Context()
	account := uuid.NewString()
	if err := s.RegisterAccount(ctx, domain.Registration{ID: account, Email: "tour@example.com", Name: "tour", Language: "en-US", Zone: "UTC", IP: "127.0.0.1", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	origin := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rollout := domain.TourRollout{StartedAt: &origin, Cloud: true}
	subject := func(id string) domain.ConsoleSubject {
		return domain.ConsoleSubject{AccountID: account, Workspace: domain.Workspace{ID: id}}
	}
	sc := subject(uuid.NewString())
	// Cloud registration alone does not enroll a user.
	if _, err := db.Exec(ctx, `update accounts set created_at='2026-12-20', initialized_at=null,first_workspace_created_at=null where id=$1`, account); err != nil {
		t.Fatal(err)
	}
	if v, err := s.AccountTour(ctx, sc, rollout); err != nil || v.UpdatedAt != nil {
		t.Fatal(v, err)
	}
	if _, err := db.Exec(ctx, `update accounts set initialized_at='2026-12-05',first_workspace_created_at='2026-11-22' where id=$1`, account); err != nil {
		t.Fatal(err)
	}
	if v, err := s.AccountTour(ctx, sc, rollout); err != nil || v.FirstWorkspace != nil {
		t.Fatal(v, err)
	}
	// Invited users fall back to initialization, including the exact boundary.
	if _, err := db.Exec(ctx, `update accounts set initialized_at='2026-12-01',first_workspace_created_at=null where id=$1`, account); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ids := make([]string, 12)
	winners := make([]string, len(ids))
	for i := range ids {
		id := uuid.NewString()
		ids[i] = id
		wg.Go(func() {
			v, err := s.AccountTour(ctx, subject(id), rollout)
			if err != nil || v.FirstWorkspace == nil {
				t.Errorf("initialize: %v %v", v, err)
				return
			}
			winners[i] = *v.FirstWorkspace
		})
		wg.Go(func() {
			if _, err := s.PatchAccountTour(ctx, subject(id), domain.TourPatch{Action: "enable_current_workspace"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := s.AccountTour(ctx, sc, domain.TourRollout{})
	if err != nil || got.FirstWorkspace == nil || !slices.Contains(ids, *got.FirstWorkspace) {
		t.Fatal(got, err)
	}
	for _, id := range winners {
		if id != *got.FirstWorkspace {
			t.Fatal("first workspace changed", winners)
		}
	}
	slices.Sort(ids)
	slices.Sort(got.Enabled)
	if !slices.Equal(ids, got.Enabled) {
		t.Fatal(got.Enabled, ids)
	}
	if _, err := db.Exec(ctx, `update account_step_by_step_tour_states set completed_task_ids='["knowledge","studio","knowledge"]',manually_disabled_workspace_ids='["a","a"]' where account_id=$1`, account); err != nil {
		t.Fatal(err)
	}
	got, err = s.PatchAccountTour(ctx, sc, domain.TourPatch{Action: "skip"})
	if err != nil || !got.Skipped || !slices.Equal(got.Result().Completed, []string{"knowledge", "studio"}) || !slices.Equal(got.Result().Disabled, []string{"a"}) {
		t.Fatal(got, err)
	}
}
