package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestConversationRecovery(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	s := repo.Store{Pool: pool}
	tenant, app, old := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'sample','chat',true,true)`, app, tenant)
	pgtest.Exec(t, pool, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,is_deleted,updated_at)
    VALUES($1,$2,'chat','old','{}','normal','api',true,now()-interval '1 day'),
    (gen_random_uuid(),$2,'chat','new','{}','normal','api',true,now()),
    (gen_random_uuid(),$2,'chat','live','{}','normal','api',false,now()-interval '1 month'),
    (gen_random_uuid(),gen_random_uuid(),'chat','orphan','{}','normal','api',true,now()-interval '1 month')`, old, app)
	if err := s.RecoverDeletions(ctx, 1); err != nil {
		t.Fatal(err)
	}
	jobs := make(chan *repo.Deletion, 16)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			job, err := s.ClaimDeletion(ctx)
			if err != nil {
				t.Error(err)
			}
			if job != nil {
				jobs <- job
			}
		})
	}
	wg.Wait()
	if len(jobs) != 1 {
		t.Fatal(len(jobs))
	}
	first := <-jobs
	if first.Tenant != tenant || first.App != app || first.Conversation != old {
		t.Fatal("wrong owner")
	}
	if err := s.FinishDeletion(ctx, *first, true); !errors.Is(err, domain.ErrChanged) {
		t.Fatal("unstaged cleanup acknowledged", err)
	}
	pgtest.Exec(t, pool, "UPDATE go_conversation_deletions SET available_at=now()-interval '1 second'")
	retry, err := s.ClaimDeletion(ctx)
	if err != nil || retry == nil || retry.Token == first.Token {
		t.Fatal(err)
	}
	if err = s.FinishDeletion(ctx, *first, false); !errors.Is(err, domain.ErrChanged) {
		t.Fatal("stale lease won", err)
	}
	if err = s.FinishDeletion(ctx, *retry, false); err != nil {
		t.Fatal(err)
	}
	if err = s.RecoverDeletions(ctx, 100); err != nil {
		t.Fatal(err)
	}
	next, err := s.ClaimDeletion(ctx)
	if err != nil || next == nil || next.Conversation == old {
		t.Fatal("retry blocked new cleanup", err)
	}
	var delay int
	if err = pool.QueryRow(ctx, "SELECT round(extract(epoch FROM available_at-now()))::int FROM go_conversation_deletions WHERE conversation_id=$1", old).Scan(&delay); err != nil || delay > 60 || delay < 55 {
		t.Fatal(delay, err)
	}
	if extra, err := s.ClaimDeletion(ctx); extra != nil || err != nil {
		t.Fatal(extra, err)
	}
}
