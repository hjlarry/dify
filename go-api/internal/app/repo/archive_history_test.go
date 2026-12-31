package repo_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func archiveHistory(t *testing.T, pool *pgxpool.Pool) archive.Batch {
	t.Helper()
	tenant, app, child, flow := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	run, node, pause := uuid.NewString(), uuid.NewString(), uuid.NewString()
	created := time.Date(2024, 8, 15, 3, 4, 5, 6000, time.UTC)
	pgtest.Exec(t, pool, `INSERT INTO workflow_runs (id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at,inputs,total_tokens)
 VALUES($1,$2,$3,$4,'workflow','debugging','draft','succeeded','account',gen_random_uuid(),$5,'{"query":"雪"}',9007199254740993)`, run, tenant, app, flow, created)
	pgtest.Exec(t, pool, `INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'service-api','end-user',gen_random_uuid())`, tenant, app, flow, run)
	pgtest.Exec(t, pool, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by)
 VALUES($1,$2,$3,gen_random_uuid(),$4,'workflow-tool',1,'root','start','Start','succeeded','account',gen_random_uuid())`, node, tenant, child, run)
	pgtest.Exec(t, pool, `INSERT INTO workflow_node_execution_offload(tenant_id,app_id,node_execution_id,type,file_id) VALUES($1,$2,$3,'outputs',gen_random_uuid())`, tenant, child, node)
	pgtest.Exec(t, pool, `INSERT INTO workflow_pauses(id,workflow_id,workflow_run_id,state_object_key,resumed_at) VALUES($1,$2,$3,'state',now())`, pause, flow, run)
	pgtest.Exec(t, pool, `INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message) VALUES(gen_random_uuid(),$1,'human-input','form','node','Message')`, pause)
	pgtest.Exec(t, pool, `INSERT INTO workflow_trigger_logs(tenant_id,app_id,workflow_id,workflow_run_id,trigger_metadata,trigger_type,trigger_data,inputs,status,queue_name,retry_count,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'{}','trigger-schedule','{}','{}','succeeded','schedule_executor',0,'account','owner')`, tenant, app, flow, run)
	w := archive.Window{End: created.Add(time.Hour), Shards: 1}
	groups, err := w.Batches([]archive.Run{{Tenant: tenant, ID: run, Created: created}})
	if err != nil {
		t.Fatal(err)
	}
	return groups[0]
}

func TestArchiveSnapshot(t *testing.T) {
	db := pgtest.Open(t)
	store := &repo.Store{Pool: db}
	b := archiveHistory(t, db)
	other := archiveHistory(t, db)
	ctx := t.Context()
	data, err := store.ArchiveSnapshot(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range archive.TableNames() {
		if len(data[name]) != 1 {
			t.Fatal(name, len(data[name]))
		}
	}
	if run := data["workflow_runs"][0]; run.String("id") != b.Runs[0].ID || run["total_tokens"] != int64(9007199254740993) || run["inputs"] != `{"query":"雪"}` {
		t.Fatal(run)
	}
	b.Runs[0].Created = b.Runs[0].Created.Add(time.Second)
	if _, err = store.ArchiveSnapshot(ctx, b); !errors.Is(err, archive.ErrDrift) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `UPDATE workflow_node_executions SET tenant_id=$1 WHERE workflow_run_id=$2`, b.Tenant, other.Runs[0].ID)
	if _, err = store.ArchiveSnapshot(ctx, other); !errors.Is(err, archive.ErrScope) {
		t.Fatal(err)
	}
}

func TestArchivePages(t *testing.T) {
	db := pgtest.Open(t)
	store := &repo.Store{Pool: db}
	tenant := "fb38ecf7-77b9-4302-ac01-623a861ec0ee"
	const spec = "00000000-0000-0000-0000-%012x"
	pgtest.Exec(t, db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT lpad(to_hex(i),32,'0')::uuid,$1,gen_random_uuid(),gen_random_uuid(),'workflow','debugging','draft',case when i=32 then 'paused' else 'succeeded' end,
 'account',gen_random_uuid(),case when i=33 then '2024-09-01'::timestamp else '2024-08-01'::timestamp end FROM generate_series(0,33) i`, tenant)
	w := archive.Window{Start: time.Date(2024, 8, 1, 0, 0, 0, 0, time.UTC), End: time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC), Shards: 16}
	for i := range 16 {
		w.Shard = i
		var after archive.Run
		for p := range 3 {
			page, err := store.ArchiveCandidates(t.Context(), w, []string{tenant}, nil, after, 1)
			if err != nil {
				t.Fatal(err)
			}
			if p == 2 {
				if len(page) != 0 {
					t.Fatal(page)
				}
				break
			}
			if len(page) != 1 || page[0].ID != fmt.Sprintf(spec, 16*p+i) {
				t.Fatal(page)
			}
			after = page[0]
		}
	}
	w.Shards, w.Shard = 1, 0
	for prefix, want := range map[string]int{"f": 32, "a": 0} {
		page, err := store.ArchiveCandidates(t.Context(), w, nil, []string{prefix}, archive.Run{}, 99)
		if err != nil || len(page) != want {
			t.Fatal(err, len(page))
		}
	}
}

func TestArchiveCatalogRecovery(t *testing.T) {
	db := pgtest.Open(t)
	s := &repo.Store{Pool: db}
	b := archiveHistory(t, db)
	w := archive.Window{End: b.Runs[0].Created.Add(time.Hour), Shards: 1}
	row := archive.Stored{Tenant: b.Tenant, Window: w, IDs: b.IDs(), Bundle: archive.Bundle{Period: b.Period, Ref: b.Ref, Runs: 1, Rows: 7, Bytes: 123, ArchivedAt: b.Runs[0].Created}}
	ctx := t.Context()
	for i := range 2 {
		row.Bytes += int64(i)
		if err := s.RegisterArchive(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	p := archive.Page{Period: b.Period, Tenants: []string{row.Tenant}, Shard: row.Shard, Limit: 1}
	entries, err := s.HistoryPage(ctx, p)
	if err != nil || len(entries) != 1 || entries[0].Bytes != 124 {
		t.Fatal(entries, err)
	}
	p.After = entries[0].CatalogID
	if entries, err = s.HistoryPage(ctx, p); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	for i := range 3 {
		bad := p
		switch i {
		case 0:
			bad.Tenants = []string{uuid.NewString()}
		case 1:
			bad.Month++
		case 2:
			bad.Shard = "00-of-02"
		}
		if _, err := s.HistoryPage(ctx, bad); !errors.Is(err, archive.ErrScope) {
			t.Fatal(i, err)
		}
	}
	if _, err = s.RequestArchiveDeletion(ctx, b.WorkspaceMonth); err != nil {
		t.Fatal(err)
	}
	if err = s.RegisterArchive(ctx, row); !errors.Is(err, archive.ErrDrift) {
		t.Fatal("reopened a pending deletion", err)
	}
	row.IDs = []string{uuid.NewString()}
	row.Ref.Bundle = archive.BundleID(row.IDs)
	if err = s.RegisterArchive(ctx, row); !errors.Is(err, archive.ErrDrift) {
		t.Fatal("added to a pending month", err)
	}
	claimed, err := s.ClaimArchiveDeletion(ctx, b.WorkspaceMonth)
	if err != nil || len(claimed) != 1 {
		t.Fatal(claimed, err)
	}
	if err = s.FinishArchiveDeletion(ctx, b.WorkspaceMonth, claimed, true); err != nil {
		t.Fatal(err)
	}
	if entries, err = s.HistoryPage(ctx, p); err != nil || len(entries) != 0 {
		t.Fatal("deleted cursor", entries, err)
	}
}
