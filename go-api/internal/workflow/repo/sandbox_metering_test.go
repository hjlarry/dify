package repo_test

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

const meterStart = "2026-05-01T00:00:00Z"

func usageReport(id string, start, ms any, meta map[string]any) metering.Event {
	e := metering.Event{ID: id, Source: "provider", Type: "sandbox.lifecycle.killed"}
	e.Payload = map[string]any{"id": id, "type": e.Type, "version": "v2", "sandboxTeamId": "project", "sandboxId": "physical", "sandboxExecutionId": "run",
		"timestamp": "2026-05-01T01:00:00Z", "eventData": map[string]any{"sandboxMetadata": meta, "execution": map[string]any{
			"startedAt": start, "executionTime": ms, "vcpuCount": json.Number("2"), "memoryMb": json.Number("512"),
		}}}
	return e
}

func TestSandboxUsageLedger(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Runs{Pool: db}
	start, _ := metering.Timestamp(meterStart)
	check := func(sql string, args ...any) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(ctx, sql, args...).Scan(&ok); err != nil || !ok {
			t.Fatal(sql, err)
		}
	}
	send := func(want metering.Counts, events ...metering.Event) {
		t.Helper()
		if got, err := s.IngestSandboxUsage(ctx, "project", start, events); err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
	partial := usageReport("same", meterStart, nil, nil)
	bad := usageReport("invalid", meterStart, -1, nil)
	if c, err := s.IngestSandboxUsage(ctx, "project", start, []metering.Event{partial, bad}); err != metering.Failure("invalid_provider_quantity") || c != (metering.Counts{}) {
		t.Fatal(c, err)
	}
	check("SELECT NOT EXISTS(SELECT 1 FROM agent_sandbox_usage_events) AND NOT EXISTS(SELECT 1 FROM agent_sandbox_executions)")
	var wg sync.WaitGroup
	var accepts, dups atomic.Int32
	for range 8 {
		wg.Go(func() {
			c, err := s.IngestSandboxUsage(ctx, "project", start, []metering.Event{partial})
			if err != nil {
				t.Error(err)
				return
			}
			accepts.Add(int32(c.Accepted))
			dups.Add(int32(c.Duplicates))
		})
	}
	wg.Wait()
	if accepts.Load() != 1 || dups.Load() != 7 {
		t.Fatal(accepts.Load(), dups.Load())
	}
	check("SELECT count(*)=2 FROM agent_sandbox_usage_events")
	check("SELECT count(*)=1 AND bool_and(quality='pending' AND revision=9 AND metered_duration_ms IS NULL) FROM agent_sandbox_executions")
	if _, err := s.SandboxUsageState(ctx, "project", start.Add(time.Second)); !errors.Is(err, metering.ImmutableStart) {
		t.Fatal(err)
	}
	state, err := s.SandboxUsageState(ctx, "project", start)
	if err != nil || state.Diagnostics != (metering.Diagnostics{Unresolved: 1, Unattributed: 1}) || !state.Checkpoint.IsZero() {
		t.Fatal(state, err)
	}

	full := usageReport("same", meterStart, json.Number("0"), nil)
	send(metering.Counts{Accepted: 1, Duplicates: 2}, full, partial, full)
	check("SELECT count(*)=1 AND sum(metered_duration_ms)=0 AND bool_and(quality='metered' AND measurement_source='provider_execution') FROM agent_sandbox_executions")
	conflict := usageReport("same", meterStart, json.Number("30"), nil)
	send(metering.Counts{Conflicts: 2, Duplicates: 1}, conflict, conflict, full)
	check("SELECT projection_status='conflict' AND projection_error_code='event_content_conflict' AND json_array_length(payload_versions)=3 FROM agent_sandbox_usage_events WHERE source='provider'")
	check("SELECT count(*)=1 AND bool_and(quality='conflict' AND metered_duration_ms=0) FROM agent_sandbox_executions")
	cp := metering.Event{ID: "checkpoint", Source: "application", Type: "collector_checkpoint", Payload: map[string]any{"mode": "full", "completed": true, "window_start": meterStart, "window_end": meterStart, "scan_started_at": meterStart, "pages": 1, "events": 0}}
	send(metering.Counts{Accepted: 1, Duplicates: 1}, cp, cp)
	state, err = s.SandboxUsageState(ctx, "project", start)
	if err != nil || state.Diagnostics != (metering.Diagnostics{Conflicts: 1, Unattributed: 1}) || !state.Checkpoint.Equal(start) || !state.FullScan.Equal(start) {
		t.Fatal(state, err)
	}
	other, err := s.SandboxUsageState(ctx, "other", start)
	if err != nil || other.Diagnostics != (metering.Diagnostics{}) || !other.Checkpoint.IsZero() {
		t.Fatal(other, err)
	}
}

func TestSandboxUsageBeforeActivation(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Runs{Pool: db}
	start, _ := metering.Timestamp(meterStart)
	prior := usageReport("prior", "2026-04-01T01:00:00Z", nil, nil)
	if got, err := s.IngestSandboxUsage(ctx, "project", start, []metering.Event{prior}); err != nil || got != (metering.Counts{Ignored: 1}) {
		t.Fatal(got, err)
	}
	prior.ID = "incomplete"
	prior.Payload["id"] = prior.ID
	partial := usageReport(prior.ID, nil, nil, nil)
	c, err := s.IngestSandboxUsage(ctx, "project", start, []metering.Event{partial, prior, partial})
	if err != nil || c != (metering.Counts{Accepted: 1, Ignored: 1, Duplicates: 1}) {
		t.Fatal(c, err)
	}
	var ok bool
	if err = db.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(projection_error_code='execution_predates_activation' AND resolution->>'scope'='excluded_before_activation')
        AND NOT EXISTS(SELECT 1 FROM agent_sandbox_executions) FROM agent_sandbox_usage_events WHERE source='provider'`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
	c, err = s.IngestSandboxUsage(ctx, "project", start, []metering.Event{usageReport("later", meterStart, 1, nil)})
	if err != nil || c.Conflicts != 1 {
		t.Fatal(c, err)
	}
}

func TestSandboxUsageAttribution(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Runs{Pool: db}
	start, _ := metering.Timestamp(meterStart)
	tenant, app, agent, ws, bid := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'app','agent',true,true)`, app, tenant)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id)VALUES($1,$2,'agent','','','roster','agent_app',$3)`, agent, tenant, app)
	exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
        VALUES($1,$2,$3,'conversation',gen_random_uuid(),'root','different')`, ws, tenant, app)
	exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
        VALUES($1,$2,$3,$4,$5,gen_random_uuid(),'snapshot','physical')`, bid, tenant, app, ws, agent)
	meta := map[string]any{"dify.tenant_id": tenant, "dify.agent_id": agent, "dify.workspace_id": ws, "dify.binding_id": bid}
	submit := func(id string, want string) {
		t.Helper()
		c, err := s.IngestSandboxUsage(ctx, "project", start, []metering.Event{usageReport(id, meterStart, 42, meta)})
		if err != nil || c.Accepted+c.Duplicates != 1 {
			t.Fatal(c, err)
		}
		var ok bool
		if err = db.QueryRow(ctx, `SELECT attribution_status=$1 AND coalesce(binding_id::text,'')=$2 AND quality='metered' FROM agent_sandbox_executions`, map[bool]string{true: "resolved", false: "unresolved"}[want != ""], want).Scan(&ok); err != nil || !ok {
			t.Fatal(id, ok, err)
		}
	}
	submit("first", "")
	exec("UPDATE agent_workspaces SET backend_workspace_ref='physical' WHERE id=$1", ws)
	meta["dify.tenant_id"] = uuid.NewString()
	submit("cross", "")
	meta["dify.tenant_id"], meta["dify.agent_id"] = tenant, uuid.NewString()
	submit("wrong-agent", "")
	meta["dify.agent_id"] = agent
	submit("first", bid)
}
