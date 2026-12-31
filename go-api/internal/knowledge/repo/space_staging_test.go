package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/redis/go-redis/v9"
)

func newStage(t *testing.T, s *repo.Store, a domain.SpaceSubject) domain.StagedUpload {
	t.Helper()
	f, err := s.InsertUpload(t.Context(), "", domain.Upload{ID: uuid.NewString(), Tenant: a.Tenant, Role: "account", Actor: a.Account, Name: "hello.md", Media: "text/markdown", Size: 4, Storage: "local", Key: "upload_files/" + a.Tenant + "/" + uuid.NewString() + ".md", Extension: "md"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.StageUpload(t.Context(), f, "Iw2DWNyOiJC0xY3utikS7i8gNXrpKlzIYbmOaP4xrLU=")
	if err != nil || u.Expires.Before(time.Now().Add(23*time.Hour)) || u.Status != "uploaded" {
		t.Fatal(u, err)
	}
	if removed, err := s.DiscardUpload(t.Context(), f); removed || err != nil {
		t.Fatal(removed, err)
	}
	return u
}
func TestSpaceStaging(t *testing.T) {
	ctx := t.Context()
	s, a, other := spaceAdmin(t)
	s.Cache = redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	defer func() { _ = s.Cache.Close() }()
	var remote string
	if err := s.Pool.QueryRow(ctx, "SELECT knowledge_space_id::text FROM knowledge_fs_control_spaces WHERE id=$1", a.Control).Scan(&remote); err != nil {
		t.Fatal(err)
	}
	u := newStage(t, s, a)
	for _, key := range []domain.StageKey{{Tenant: a.Tenant, Account: other, ID: u.ID}, {Tenant: uuid.NewString(), Account: a.Account, ID: u.ID}} {
		if _, err := s.BeginStageClaim(ctx, key, a.Control); !errors.Is(err, domain.ErrStageMissing) {
			t.Fatal(err)
		}
		if _, err := s.AbortStage(ctx, key); !errors.Is(err, domain.ErrStageMissing) {
			t.Fatal(err)
		}
	}
	if err := s.WithStageClaim(ctx, u.StageKey, func(lock context.Context) error {
		for range 16 {
			if err := s.WithStageClaim(lock, u.StageKey, func(context.Context) error { return nil }); !errors.Is(err, domain.ErrStageConflict) {
				t.Fatal(err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.WithStageClaim(ctx, u.StageKey, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	first, err := s.BeginStageClaim(ctx, u.StageKey, a.Control)
	if err != nil || first.Version != 1 || first.Status != "claiming" || first.Control != a.Control || first.Key != u.Key {
		t.Fatal(first, err)
	}
	if _, err := s.AbortStage(ctx, u.StageKey); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	if resumed, err := s.BeginStageClaim(ctx, u.StageKey, a.Control); err != nil || resumed != first {
		t.Fatal(resumed, first, err)
	}
	if _, err := s.PrepareStage(ctx, first, uuid.NewString(), uuid.NewString()); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	session := uuid.NewString()
	prepared, err := s.PrepareStage(ctx, first, remote, session)
	if err != nil || prepared.Version != 2 {
		t.Fatal(prepared, err)
	}
	if err := s.FailStage(ctx, first, "late"); err != nil {
		t.Fatal(err)
	}
	if err := s.FailStage(ctx, prepared, "temporary"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AbortStage(ctx, u.StageKey); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	if _, err := s.BeginStageClaim(ctx, u.StageKey, uuid.NewString()); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	retry, err := s.BeginStageClaim(ctx, u.StageKey, a.Control)
	if err != nil || retry.Version != 4 || retry.Session != session || retry.Remote != remote {
		t.Fatal(retry, err)
	}
	if _, err := s.FinishStage(ctx, prepared, uuid.NewString(), uuid.NewString()); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	asset, job := uuid.NewString(), uuid.NewString()
	done, err := s.FinishStage(ctx, retry, asset, job)
	if err != nil || done.Version != 5 || done.Status != "claimed" {
		t.Fatal(done, err)
	}
	if same, err := s.FinishStage(ctx, retry, uuid.NewString(), uuid.NewString()); err != nil || same.Asset != asset || same.Job != job {
		t.Fatal(same, err)
	}
	var used bool
	if err := s.Pool.QueryRow(ctx, "SELECT used AND used_by=$2 AND used_at IS NOT NULL FROM upload_files WHERE id=$1", u.FileID, a.Account).Scan(&used); err != nil || !used {
		t.Fatal(used, err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE knowledge_fs_staged_uploads SET expires_at=now()-interval '1 day'")
	if err := s.FailStage(ctx, retry, "late"); err != nil {
		t.Fatal(err)
	}
	if replay, err := s.BeginStageClaim(ctx, u.StageKey, a.Control); err != nil || replay.Status != "claimed" || replay.Asset != asset || replay.Job != job {
		t.Fatal(replay, err)
	}
	if _, err := s.BeginStageClaim(ctx, u.StageKey, uuid.NewString()); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
	if _, err := s.AbortStage(ctx, u.StageKey); !errors.Is(err, domain.ErrStageConflict) {
		t.Fatal(err)
	}
}

func TestSpaceStagingExpiry(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	aborted := newStage(t, s, a)
	if f, err := s.AbortStage(ctx, aborted.StageKey); err != nil || f.Key != aborted.Key {
		t.Fatal(f, err)
	}
	if f, err := s.AbortStage(ctx, aborted.StageKey); err != nil || f.Key != "" {
		t.Fatal(f, err)
	}
	if _, err := s.BeginStageClaim(ctx, aborted.StageKey, a.Control); !errors.Is(err, domain.ErrStageMissing) {
		t.Fatal(err)
	}
	var remote string
	if err := s.Pool.QueryRow(ctx, "SELECT knowledge_space_id::text FROM knowledge_fs_control_spaces WHERE id=$1", a.Control).Scan(&remote); err != nil {
		t.Fatal(err)
	}
	prepared, err := s.BeginStageClaim(ctx, newStage(t, s, a).StageKey, a.Control)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err = s.PrepareStage(ctx, prepared, remote, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FailStage(ctx, prepared, "failed"); err != nil {
		t.Fatal(err)
	}
	due := map[string]string{aborted.ID: aborted.Key}
	for i := range 16 {
		u := newStage(t, s, a)
		due[u.ID] = u.Key
		if i%2 == 1 {
			row, err := s.BeginStageClaim(ctx, u.StageKey, a.Control)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.FailStage(ctx, row, "failed"); err != nil {
				t.Fatal(err)
			}
		}
		pgtest.Exec(t, s.Pool, "UPDATE knowledge_fs_staged_uploads SET expires_at=now()-interval '1 day' WHERE id=$1", u.ID)
		if _, err := s.BeginStageClaim(ctx, u.StageKey, a.Control); !errors.Is(err, domain.ErrStageMissing) {
			t.Fatal(err)
		}
	}
	pgtest.Exec(t, s.Pool, "UPDATE knowledge_fs_staged_uploads SET expires_at=now()-interval '1 day' WHERE id=$1", prepared.ID)
	if _, err := s.BeginStageClaim(ctx, prepared.StageKey, a.Control); !errors.Is(err, domain.ErrStageMissing) {
		t.Fatal(err)
	}
	type sweep struct {
		count int
		files []domain.StageRelease
		err   error
	}
	results := make(chan sweep, 8)
	for range cap(results) {
		go func() { n, files, err := s.ExpireStages(ctx, 2); results <- sweep{n, files, err} }()
	}
	var count int
	for range cap(results) {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		count += result.count
		for _, file := range result.files {
			if due[file.ID] != file.Key {
				t.Fatal(file)
			}
		}
	}
	if count != 16 {
		t.Fatal(count)
	}
	n, files, err := s.ExpireStages(ctx, 32)
	if err != nil || n != 0 || len(files) != len(due) {
		t.Fatal(n, len(files), err)
	}
	var released []string
	for _, file := range files {
		if due[file.ID] != file.Key {
			t.Fatal(file)
		}
		if file.ID != aborted.ID {
			released = append(released, file.ID)
		}
	}
	if err := s.ReleasedStages(ctx, released); err != nil {
		t.Fatal(err)
	}
	if _, files, err := s.ExpireStages(ctx, 32); err != nil || len(files) != 1 || files[0].ID != aborted.ID {
		t.Fatal(files, err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE knowledge_fs_staged_uploads SET expires_at=now()-interval '8 days' WHERE id=$1", aborted.ID)
	if _, files, err := s.ExpireStages(ctx, 32); err != nil || len(files) > 0 {
		t.Fatal(files, err)
	}
}

func TestSpaceStageClaimRace(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	controls := make([]string, 8)
	for i := range controls {
		controls[i] = uuid.NewString()
		pgtest.Exec(t, s.Pool, "INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state) VALUES($1,$2,$3,$4,gen_random_uuid(),'active')", controls[i], a.Tenant, a.Account, uuid.NewString())
	}
	for range 8 {
		u := newStage(t, s, a)
		if _, err := s.BeginStageClaim(ctx, u.StageKey, uuid.NewString()); !errors.Is(err, domain.ErrStageMissing) {
			t.Fatal(err)
		}
		results := make(chan error, 16)
		for i := range cap(results) {
			go func() {
				if i%2 == 0 {
					_, err := s.BeginStageClaim(ctx, u.StageKey, controls[i/2])
					results <- err
				} else {
					f, err := s.AbortStage(ctx, u.StageKey)
					if err == nil && f.Key == "" {
						err = domain.ErrStageMissing
					}
					results <- err
				}
			}()
		}
		var changed int
		for range cap(results) {
			err := <-results
			if err == nil {
				changed++
			} else if !errors.Is(err, domain.ErrStageConflict) && !errors.Is(err, domain.ErrStageMissing) {
				t.Fatal(err)
			}
		}
		if changed != 1 {
			t.Fatal(changed)
		}
	}
}
