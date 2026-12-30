package repo_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSpaceInitialDelivery(t *testing.T) {
	ctx := t.Context()
	s, a, _ := spaceAdmin(t)
	r := domain.ProvisionRequest{Name: "space with source", Slug: "initial", LifecycleBinding: domain.LifecycleBinding{IdempotencyKey: "source-1"}}
	c := domain.SpaceCreation{Request: r, Initial: domain.Object{"kind": "online_drive", "selection": []any{"file-id"}, "parameters": domain.Object{"key": json.Number("9007199254740993")}}}
	create := func() (domain.SpaceCreated, error) {
		return s.CreateSpace(ctx, domain.Scope{Tenant: a.Tenant, Account: a.Account}, c)
	}
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	exec(`ALTER TABLE go_knowledge_fs_initial_sources ADD CONSTRAINT reject_insert CHECK(false)`)
	if _, err := create(); err == nil {
		t.Fatal("task staging failure ignored")
	}
	var rows int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_fs_lifecycle_outbox`).Scan(&rows); err != nil || rows != 0 {
		t.Fatal(rows, err)
	}
	exec(`ALTER TABLE go_knowledge_fs_initial_sources DROP CONSTRAINT reject_insert`)
	created, err := create()
	if err != nil {
		t.Fatal(err)
	}
	if other, err := create(); err != nil || other != created {
		t.Fatal(other, err)
	}
	c.Initial["selection"] = []any{"other"}
	if _, err := create(); !errors.Is(err, domain.ErrProductConflict) {
		t.Fatal(err)
	}
	c.Initial["selection"] = []any{"file-id"}
	claim := func() *domain.InitialSource {
		j, err := s.ClaimInitialSource(ctx, 30)
		if err != nil {
			t.Error(err)
		}
		return j
	}
	contend := func() *domain.InitialSource {
		ch := make(chan *domain.InitialSource, 16)
		for range cap(ch) {
			go func() { ch <- claim() }()
		}
		var picked *domain.InitialSource
		for range cap(ch) {
			j := <-ch
			if j != nil {
				if picked != nil {
					t.Error("two claimants")
				}
				picked = j
			}
		}
		if picked == nil {
			t.Fatal("no claimant")
		}
		return picked
	}
	first := contend()
	if first.Account != a.Account || first.Control != created.Control || first.Command != created.OperationID || first.SpaceState != "provisioning" || first.Attempt != 1 || first.Payload["parameters"].(map[string]any)["key"] != json.Number("9007199254740993") {
		t.Fatal(first)
	}
	exec(`UPDATE knowledge_fs_control_spaces SET state='active',knowledge_space_id=gen_random_uuid() WHERE id=$1`, created.Control)
	due := func() { exec(`UPDATE go_knowledge_fs_initial_sources SET available_at=clock_timestamp()`) }
	due()
	next := contend()
	if next.SpaceState != "active" || next.Attempt != 2 || first.Receipt == next.Receipt {
		t.Fatal(next)
	}
	if err = s.SettleInitialSource(ctx, *first, domain.SourceFailed); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	next.Workflow = "workflow-1"
	if err = s.SettleInitialSource(ctx, *next, domain.SourcePending); err != nil {
		t.Fatal(err)
	}
	if j := claim(); j != nil {
		t.Fatal("missed retry delay")
	}
	due()
	restart := claim()
	if restart == nil || restart.Workflow != next.Workflow || restart.Attempt != 3 {
		t.Fatal(restart)
	}
	changed := *restart
	changed.Workflow = "workflow-2"
	if err = s.SettleInitialSource(ctx, changed, domain.SourceImported); !errors.Is(err, domain.ErrLifecycleLease) {
		t.Fatal(err)
	}
	if err = s.SettleInitialSource(ctx, *restart, domain.SourceImported); err != nil {
		t.Fatal(err)
	}
	if _, err = create(); err != nil {
		t.Fatal(err)
	}
	due()
	if claim() != nil {
		t.Fatal("restarted a completed import")
	}
	if err = s.Pool.QueryRow(ctx, `SELECT count(*) FROM go_knowledge_fs_initial_sources WHERE state='completed' AND payload IS NULL AND lease IS NULL`).Scan(&rows); err != nil || rows != 1 {
		t.Fatal(rows, err)
	}
	c.Request.Slug, c.Request.IdempotencyKey = "other", "source-2"
	if _, err = create(); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE go_knowledge_fs_initial_sources SET attempts=180 WHERE state='queued'`)
	last := claim()
	if last == nil || last.Attempt != 181 {
		t.Fatal(last)
	}
	if err = s.SettleInitialSource(ctx, *last, domain.SourcePending); err != nil {
		t.Fatal(err)
	}
	due()
	if claim() != nil {
		t.Fatal("retried after exhaustion")
	}
}
