package retention_test

import (
	"context"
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
		app := uuid.NewString()
		c.exec("INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'test','workflow',true,true)", app, tenant)
		for range 4 {
			id := c.run("failed", h.Start)
			c.exec("UPDATE workflow_runs SET tenant_id=$2,app_id=$3 WHERE id=$1", id, tenant, app)
		}
	}
	c.historyRows()
	c.exec("UPDATE go_workflow_jobs SET state='running' WHERE run_id=$1", locked)
	h.DryRun = true
	r, err := h.CleanWorkflowRuns(ctx)
	if err != nil || r != (retention.Result{Scanned: 17, Eligible: 4, Related: allCounts(4)}) {
		t.Fatal(err, r)
	}
	c.checkRuns(23)
	h.DryRun = false
	r, err = h.CleanWorkflowRuns(ctx)
	if err != nil || r != (retention.Result{Scanned: 17, Eligible: 4, Deleted: 4, Related: allCounts(4)}) {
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

func TestPreciseRunLogs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c := setup(t)
	h := c.history
	h.Batch = 1
	c.billing.err = errors.New("precise job must not request subscriptions")
	target := uuid.NewString()
	selected := c.run("succeeded", h.Start)
	selected2 := c.run("failed", h.Start)
	paused := c.run("paused", h.Start)
	recent := c.run("stopped", h.Before)
	outside := c.run("stopped", h.Start)
	for _, run := range []string{selected, selected2, recent, paused} {
		c.exec("UPDATE workflow_runs SET workflow_id=$1 WHERE id=$2", target, run)
	}
	c.historyRows()
	c.message(h.Before, selected)
	c.message(h.Before, selected2)
	empty := c.conversation
	c.conversation = uuid.NewString()
	c.exec("INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'advanced-chat','mixed','{}','normal','api')", c.conversation, c.app)
	c.message(h.Start, selected)
	other := c.message(h.Start, outside)
	c.message(h.Start, paused)
	c.message(h.Before, recent)
	c.exec("INSERT INTO workflow_conversation_variables(id,conversation_id,app_id,data) SELECT gen_random_uuid(),id,app_id,'{}' FROM conversations")
	c.exec("INSERT INTO message_chains(message_id,type) SELECT id,'test' FROM messages")
	c.exec("INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,from_source) SELECT app_id,conversation_id,id,'like','api' FROM messages")
	if _, err := h.CleanRunLogs(ctx, []string{target, "bad"}); err == nil {
		t.Fatal("malformed workflow list ignored")
	}
	h.DryRun = true
	r, err := h.CleanRunLogs(ctx, []string{target})
	if err != nil || r != (retention.Result{Scanned: 2, Eligible: 2, Related: allCounts(2)}) {
		t.Fatal(r, err)
	}
	c.checkRuns(5)
	c.count(6, "messages", "true")
	h.DryRun = false
	r, err = h.CleanRunLogs(ctx, []string{target})
	if err != nil || r != (retention.Result{Scanned: 2, Eligible: 2, Deleted: 2, Related: allCounts(2)}) {
		t.Fatal(r, err)
	}
	c.checkRuns(3)
	c.count(0, "conversations", "id=$1", empty)
	c.count(1, "conversations", "id=$1", c.conversation)
	c.count(0, "workflow_conversation_variables", "conversation_id=$1", empty)
	c.count(1, "workflow_conversation_variables", "conversation_id=$1", c.conversation)
	c.count(1, "messages", "id=$1", other)
	for _, table := range []string{"messages", "message_feedbacks", "message_chains"} {
		c.count(3, table, "true")
	}
	r, err = h.CleanRunLogs(ctx, nil)
	if err != nil || r.Deleted != 1 {
		t.Fatal(r, err)
	}
	c.checkRuns(2)
	c.count(1, "conversations", "true")
	c.count(2, "messages", "true")
}

func TestPreciseRunLocks(t *testing.T) {
	c := setup(t)
	h := c.history
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	id := c.run("succeeded", h.Start)
	c.message(h.Start, id)
	c.historyRows()
	// A new turn holds the conversation while inserting its message.
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `UPDATE conversations SET updated_at=now() WHERE id=$1`, c.conversation); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source)
 VALUES($1,$2,'{}','live','{}',0,'body',0,'USD','api')`, c.app, c.conversation); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, e := h.CleanRunLogs(ctx, nil); result <- e }()
	end := time.Now().Add(3 * time.Second)
	for {
		var waiting bool
		if err = c.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::int=ANY(pg_blocking_pids(pid)))", tx.Conn().PgConn().PID()).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(end) {
			t.Fatal("sweep did not wait on the chat turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-result; err != nil {
		t.Fatal(err)
	}
	c.checkRuns(0)
	c.count(1, "conversations", "true")
	c.count(1, "messages", "query='live'")
}

func TestPreciseRunRollback(t *testing.T) {
	c := setup(t)
	h := c.history
	c.message(h.Start, c.run("failed", h.Start))
	c.historyRows()
	c.exec("INSERT INTO message_chains(message_id,type) SELECT id,'test' FROM messages")
	c.exec("CREATE SEQUENCE sweep_attempt")
	c.exec(`CREATE FUNCTION fail_expiry() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM nextval('sweep_attempt'); RAISE EXCEPTION 'busy'; END; $$`)
	c.exec("CREATE TRIGGER cancel_expiry BEFORE DELETE ON workflow_runs FOR EACH ROW EXECUTE FUNCTION fail_expiry()")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := h.CleanRunLogs(ctx, nil); result <- err }()
	for {
		var attempted bool
		if err := c.pool.QueryRow(ctx, "SELECT is_called FROM sweep_attempt").Scan(&attempted); err != nil {
			t.Fatal(err)
		}
		if attempted {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-result; err == nil {
		t.Fatal("failed page succeeded")
	}
	c.checkRuns(1)
	c.count(1, "messages", "true")
	c.count(1, "message_chains", "true")
	c.count(1, "conversations", "true")
	c.exec("DROP TRIGGER cancel_expiry ON workflow_runs")
	retry, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	if r, err := h.CleanRunLogs(retry, nil); err != nil || r.Deleted != 1 {
		t.Fatal(r, err)
	}
	c.checkRuns(0)
	c.count(0, "conversations", "true")
}

func allCounts(n int64) retention.RunCounts {
	return retention.RunCounts{Runs: n, NodeExecutions: n, Offloads: n, AppLogs: n, TriggerLogs: n, PauseReasons: n, Pauses: n}
}

func TestHistoryActiveWork(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	ids := make([]string, 6)
	for i := range ids {
		ids[i] = c.run("succeeded", c.history.Start)
	}
	c.historyRows()
	c.message(c.history.Start, ids[0])
	c.exec("UPDATE go_workflow_jobs SET effect_pending=true WHERE run_id=$1", ids[0])
	c.exec("INSERT INTO go_workflow_form_mail(recipient_id,run_id)VALUES(gen_random_uuid(),$1)", ids[1])
	c.exec("UPDATE workflow_pauses SET resumed_at=NULL WHERE workflow_run_id=$1", ids[2])
	c.exec("UPDATE workflow_trigger_logs SET status='retrying' WHERE workflow_run_id=$1", ids[3])
	call := c.message(c.history.Start, ids[4])
	c.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at)
 VALUES($1,$2,$3,$3,'dify',gen_random_uuid(),'hash','value','running','[]',now())`, call, c.tenant, ids[4])
	msg := c.message(c.history.Start, ids[5])
	c.exec(`INSERT INTO go_message_tasks(task_id,tenant_id,app_id,message_id,expires_at)
 VALUES(gen_random_uuid(),$1,$2,$3,now()+interval '1 hour')`, c.tenant, c.app, msg)
	for _, dry := range []bool{true, false} {
		h := c.history
		h.DryRun = dry
		if r, err := h.CleanWorkflowRuns(ctx); err != nil || r.Eligible != 0 {
			t.Fatal(r, err)
		}
		if r, err := h.CleanMessages(ctx); err != nil || r.Eligible != 0 {
			t.Fatal(r, err)
		}
		c.checkRuns(6)
		c.count(3, "messages", "true")
	}
	c.exec("UPDATE go_workflow_jobs SET effect_pending=false")
	c.exec("DELETE FROM go_workflow_form_mail")
	c.exec("UPDATE workflow_pauses SET resumed_at=now()")
	c.exec("UPDATE workflow_trigger_logs SET status='failed'")
	c.exec("UPDATE agent_calls SET terminal_at=now()")
	c.exec("UPDATE go_message_tasks SET expires_at=now()-interval '1 second'")
	if r, err := c.history.CleanMessages(ctx); err != nil || r.Deleted != 3 {
		t.Fatal(r, err)
	}
	if r, err := c.history.CleanWorkflowRuns(ctx); err != nil || r.Deleted != 6 {
		t.Fatal(r, err)
	}
	c.checkRuns(0)
}
