package retention_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

func (c *fixture) historyRows() {
	c.t.Helper()
	c.exec(`INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'api','account',created_by FROM workflow_runs`)
	c.exec(`INSERT INTO workflow_trigger_logs(tenant_id,app_id,workflow_id,workflow_run_id,trigger_metadata,trigger_type,trigger_data,inputs,status,queue_name,retry_count,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'{}','schedule','{}','{}','succeeded','test',0,'account',created_by FROM workflow_runs`)
	c.exec(`INSERT INTO workflow_node_executions(tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,index,node_id,node_type,title,status,created_by_role,created_by)
 SELECT tenant_id,gen_random_uuid(),workflow_id,'workflow-tool',id,0,'start','start','Start','succeeded','account',created_by FROM workflow_runs`)
	c.exec(`INSERT INTO workflow_node_execution_offload(tenant_id,app_id,node_execution_id,type,file_id)
 SELECT tenant_id,app_id,id,'inputs',gen_random_uuid() FROM workflow_node_executions`)
	c.exec(`INSERT INTO workflow_pauses(workflow_id,workflow_run_id,state_object_key,resumed_at)
 SELECT workflow_id,id,id::text,now() FROM workflow_runs`)
	c.exec(`INSERT INTO workflow_pause_reasons(id,pause_id,type_,form_id,node_id,message)
 SELECT gen_random_uuid(),id,'hitl_required','test','form','wait' FROM workflow_pauses`)
	c.exec(`INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state)
 SELECT id,tenant_id,app_id,gen_random_uuid(),'','finished' FROM workflow_runs`)
	c.exec(`INSERT INTO go_workflow_events(tenant_id,app_id,run_id,seq,kind,body)
 SELECT tenant_id,app_id,id,1,'workflow_finished','' FROM workflow_runs`)
}
func (c *fixture) checkRuns(n int) {
	c.t.Helper()
	for _, table := range []string{"workflow_runs", "workflow_app_logs", "workflow_node_executions", "workflow_node_execution_offload", "workflow_trigger_logs", "workflow_pauses", "workflow_pause_reasons", "go_workflow_jobs", "go_workflow_events"} {
		c.count(n, table, "true")
	}
}

func TestExpiredWorkflowRuns(t *testing.T) {
	c := setup(t)
	ctx, h := t.Context(), c.history
	for _, status := range []string{"succeeded", "failed", "partial-succeeded", "stopped"} {
		id := c.run(status, h.Start)
		c.message(h.Start, id)
	}
	for _, status := range []string{"running", "scheduled", "paused", "unknown"} {
		c.run(status, h.Start)
	}
	c.run("succeeded", h.Start.Add(-time.Microsecond))
	c.run("succeeded", h.Before)
	locked := c.run("succeeded", h.Start)
	paid, protected, grace := uuid.NewString(), c.billing.protected, uuid.NewString()
	c.billing.eligible[protected] = -1
	c.billing.eligible[grace] = time.Now().Unix()
	for _, tenant := range []string{paid, protected, grace} {
		for range 4 {
			id := c.run("failed", h.Start)
			c.exec("UPDATE workflow_runs SET tenant_id=$2 WHERE id=$1", id, tenant)
		}
	}
	c.historyRows()
	c.exec("UPDATE go_workflow_jobs SET state='running' WHERE run_id=$1", locked)
	h.DryRun = true
	r, err := h.CleanWorkflowRuns(ctx)
	if err != nil || r != (retention.Result{Scanned: 17, Eligible: 4}) {
		t.Fatal(err, r)
	}
	c.checkRuns(23)
	h.DryRun = false
	r, err = h.CleanWorkflowRuns(ctx)
	if err != nil || r != (retention.Result{Scanned: 17, Eligible: 4, Deleted: 4}) {
		t.Fatal(err, r)
	}
	c.checkRuns(19)
	c.count(4, "messages", "true")
	c.count(1, "conversations", "true")
	c.count(1, "go_workflow_jobs", "run_id=$1", locked)
	h.Policy, err = commercial.NewHistoryPolicy(ctx, "ENTERPRISE", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err = h.CleanWorkflowRuns(ctx)
	if err != nil || r.Deleted != 12 {
		t.Fatal(r, err)
	}
	c.checkRuns(7)
}

func TestExpiredWorkflowRunsRecheck(t *testing.T) {
	ctx := t.Context()
	c := setup(t)
	h := c.history
	id := c.run("succeeded", h.Start)
	c.historyRows()
	c.billing.err = errors.New("no plans")
	if r, err := h.CleanWorkflowRuns(ctx); err == nil || r.Deleted != 0 {
		t.Fatal(r, err)
	}
	c.billing.err = nil
	c.billing.onLookup = func() { c.exec("UPDATE workflow_runs SET status='paused' WHERE id=$1", id) }
	if r, err := h.CleanWorkflowRuns(ctx); err != nil || r.Deleted != 0 {
		t.Fatal(r, err)
	}
	c.checkRuns(1)
	c.exec("UPDATE workflow_runs SET status='succeeded' WHERE id=$1", id)
	c.exec("DELETE FROM go_workflow_jobs")
	c.exec(`INSERT INTO workflow_node_executions(tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,index,node_id,node_type,title,status,created_by_role,created_by)
 SELECT gen_random_uuid(),app_id,workflow_id,'workflow-tool',id,0,'cross','start','Start','succeeded','account',created_by FROM workflow_runs`)
	if r, err := h.CleanWorkflowRuns(ctx); err != nil || r.Deleted != 1 {
		t.Fatal(r, err)
	}
	c.count(1, "workflow_node_executions", "node_id='cross'")
	c.count(0, "workflow_node_execution_offload", "true")
}

func TestExpiredWorkflowRunsConcurrent(t *testing.T) {
	c := setup(t)
	h, ctx := c.history, t.Context()
	for range 31 {
		c.run("succeeded", h.Start)
	}
	c.historyRows()
	c.exec(`CREATE FUNCTION cancel_run_expiry() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`)
	c.exec("CREATE TRIGGER cancel_expiry BEFORE DELETE ON workflow_runs FOR EACH ROW EXECUTE FUNCTION cancel_run_expiry()")
	if r, err := h.CleanWorkflowRuns(ctx); err == nil || r.Deleted != 0 {
		t.Fatal(r, err)
	}
	c.checkRuns(31)
	c.exec("DROP TRIGGER cancel_expiry ON workflow_runs")
	var wg sync.WaitGroup
	counts := make(chan int64, 8)
	for range cap(counts) {
		wg.Go(func() {
			r, err := h.CleanWorkflowRuns(ctx)
			if err != nil {
				t.Error(err)
			}
			counts <- r.Deleted
		})
	}
	wg.Wait()
	close(counts)
	var total int64
	for n := range counts {
		total += n
	}
	if total != 31 {
		t.Fatal(total)
	}
	c.checkRuns(0)
}
