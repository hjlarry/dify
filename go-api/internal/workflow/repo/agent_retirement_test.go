package repo_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func seedRunWorkspace(t *testing.T, s repo.Runs, o domain.RunOwner, kind string) (string, string) {
	t.Helper()
	id, participant := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, `WITH workspace AS (
		INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *
	)
	INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
	SELECT $8,tenant_id,app_id,id,gen_random_uuid(),gen_random_uuid(),'snapshot',$9 FROM workspace`,
		id, o.Tenant, o.App, kind, o.Run, uuid.NewString(), "workspace-"+id, participant, "binding-"+participant)
	return id, participant
}

func checkRunWorkspace(t *testing.T, s repo.Runs, id string, retired bool) {
	t.Helper()
	var live, closed, queued bool
	err := s.Pool.QueryRow(t.Context(), `SELECT
		w.status='active' AND w.active_guard=1 AND w.retired_at IS NULL AND b.status='active' AND b.retired_at IS NULL,
		w.status='retired' AND w.active_guard IS NULL AND w.retired_at IS NOT NULL AND b.status='retired' AND b.retired_at IS NOT NULL,
		EXISTS(SELECT FROM go_agent_collection q WHERE q.tenant_id=w.tenant_id AND q.kind='workspace' AND q.resource_id=w.id)
		FROM agent_workspaces w JOIN agent_workspace_bindings b ON b.workspace_id=w.id AND b.tenant_id=w.tenant_id
		WHERE w.id=$1`, id).Scan(&live, &closed, &queued)
	if err != nil || live == retired || closed != retired || queued != retired {
		t.Fatalf("workspace %s live=%t retired=%t queued=%t want retired=%t: %v", id, live, closed, queued, retired, err)
	}
}

// spec: agent-v2-workflow-execution/release-all-workflow-iteration-workspaces
func TestRunAgentWorkspaceRetirement(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	for _, status := range []string{"partial-succeeded", "succeeded", "failed", "stopped"} {
		t.Run(status, func(t *testing.T) {
			ctx := t.Context()
			j := dispatch(t, s, execution(t, s))
			o := j.Owner
			var owned, unrelated []string
			for range 3 {
				id, _ := seedRunWorkspace(t, s, o, "workflow_run")
				owned = append(owned, id)
			}
			child := o
			child.App, child.Workflow = uuid.NewString(), uuid.NewString()
			id, participant := seedRunWorkspace(t, s, child, "workflow_run")
			step := agentExecution(t, s.Pool, child)
			pgtest.Exec(t, s.Pool, "UPDATE workflow_node_executions SET triggered_from='workflow-tool',agent_workspace_binding_id=$2 WHERE id=$1", step.Execution, participant)
			owned = append(owned, id)
			otherRun, otherTenant := o, o
			otherRun.Run, otherTenant.Tenant = uuid.NewString(), uuid.NewString()
			for _, owner := range []domain.RunOwner{child, otherRun, otherTenant} {
				id, _ := seedRunWorkspace(t, s, owner, "workflow_run")
				unrelated = append(unrelated, id)
			}
			conversation, _ := seedRunWorkspace(t, s, o, "conversation")
			unrelated = append(unrelated, conversation)
			form, submission := newForm(o, "gate")
			pause, end := suspended(j, form)
			if err := s.Suspend(ctx, j, pause, end); err != nil {
				t.Fatal(err)
			}
			for _, id := range owned {
				checkRunWorkspace(t, s, id, false)
			}
			if err := s.SubmitForm(ctx, submission, time.Hour); err != nil {
				t.Fatal(err)
			}
			next, ok, err := s.Claim(ctx, o.Run, time.Minute)
			if err != nil || !ok || next.PauseID != pause.Pause.ID {
				t.Fatal(ok, err)
			}
			bad := endOf(next, status)
			bad.Events[0].Body = nil
			if err = s.Finish(ctx, next, bad); !errors.Is(err, domain.ErrRunConflict) {
				t.Fatal(err)
			}
			for _, id := range owned {
				checkRunWorkspace(t, s, id, false)
			}
			if err = s.Finish(ctx, next, endOf(next, status)); err != nil {
				t.Fatal(err)
			}
			for _, id := range unrelated {
				checkRunWorkspace(t, s, id, false)
			}
			for _, id := range owned {
				checkRunWorkspace(t, s, id, true)
			}
			for range owned {
				job, found, err := s.ClaimAgentCollection(ctx)
				if err != nil || !found || job.Workspace != "workspace-"+job.ID || job.Tenant != o.Tenant || len(job.Bindings) != 1 {
					t.Fatal(found, job.ID, err)
				}
				if err = s.FinishAgentCollection(ctx, job); err != nil {
					t.Fatal(err)
				}
			}
			if n, err := s.QueueAgentCollection(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		})
	}
}

func TestInterruptedDebugAgentWorkspaceRetirement(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	o := execution(t, s).Owner
	o.Role = "account"
	step := agentExecution(t, s.Pool, o)
	pgtest.Exec(t, s.Pool, "UPDATE workflow_node_executions SET triggered_from='single-step',workflow_run_id=NULL WHERE id=$1", step.Execution)
	other, _ := seedRunWorkspace(t, s, o, "workflow_run")
	standalone := o
	standalone.Run = step.Execution
	owned, _ := seedRunWorkspace(t, s, standalone, "workflow_run")
	d := repo.DebugStep{Runs: s, Started: domain.NodeRecord{ID: step.Execution, Node: step.Node, Type: "agent"}}
	if err := d.Interrupt(t.Context(), o, "disconnected"); err != nil {
		t.Fatal(err)
	}
	checkRunWorkspace(t, s, other, false)
	checkRunWorkspace(t, s, owned, true)
}
