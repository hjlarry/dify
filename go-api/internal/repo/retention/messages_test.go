package retention_test

import (
	"errors"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
	"sync"
	"testing"
	"time"
)

func TestExpiredMessages(t *testing.T) {
	ctx := t.Context()
	c := setup(t)
	h := c.history
	c.message(h.Start.Add(-time.Microsecond), nil)
	c.message(h.Before, nil)
	for _, status := range []string{"running", "paused", "scheduled"} {
		c.message(h.Start, c.run(status, h.Start))
	}
	live := c.message(h.Start, nil)
	stale := c.message(h.Start, nil)
	c.exec(`INSERT INTO go_message_tasks(task_id,tenant_id,app_id,message_id,expires_at)
 VALUES(gen_random_uuid(),$1,$2,$3,now()+interval '1 minute'),(gen_random_uuid(),$1,$2,$4,now()-interval '1 minute')`, c.tenant, c.app, live, stale)
	for range 10 {
		c.message(h.Start, nil)
	}
	c.exec("INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,from_source) SELECT app_id,conversation_id,id,'like','api' FROM messages")
	c.exec("INSERT INTO message_chains(message_id,type) SELECT id,'test' FROM messages")
	c.exec(`INSERT INTO message_agent_thoughts(message_id,"position",created_by_role,created_by) SELECT id,1,'account',gen_random_uuid() FROM messages`)
	c.exec(`INSERT INTO message_files(message_id,type,transfer_method,created_by_role,created_by) SELECT id,'image','local_file','account',gen_random_uuid() FROM messages`)
	c.exec(`INSERT INTO dataset_retriever_resources(message_id,"position",dataset_id,dataset_name,document_name,content,retriever_from,created_by) SELECT id,1,gen_random_uuid(),'db','name','text','dev',gen_random_uuid() FROM messages`)
	c.exec(`INSERT INTO execution_extra_contents(id,type,workflow_run_id,message_id) SELECT gen_random_uuid(),'test',gen_random_uuid(),id FROM messages`)
	check := func(n int) {
		t.Helper()
		for _, table := range []string{"messages", "message_feedbacks", "message_chains", "message_agent_thoughts", "message_files", "dataset_retriever_resources"} {
			c.count(n, table, "true")
		}
		c.count(1, "conversations", "true")
		c.count(17, "execution_extra_contents", "true") // separate workflow lifecycle
	}
	h.DryRun = true
	r, err := h.CleanMessages(ctx)
	if err != nil || r != (retention.Result{Scanned: 15, Eligible: 11}) {
		t.Fatal(r, err)
	}
	check(17)
	h.DryRun = false
	r, err = h.CleanMessages(ctx)
	if err != nil || r != (retention.Result{Scanned: 15, Eligible: 11, Deleted: 11}) {
		t.Fatal(r, err)
	}
	check(6)
	c.count(1, "go_message_tasks", "message_id=$1", live)
	c.count(0, "go_message_tasks", "message_id=$1", stale)
	r, err = h.CleanMessages(ctx)
	if err != nil || r.Deleted != 0 {
		t.Fatal(r, err)
	}
	h.Start = time.Time{}
	h.Policy, err = commercial.NewHistoryPolicy(ctx, "COMMUNITY", nil, 21)
	if err != nil {
		t.Fatal(err)
	}
	r, err = h.CleanMessages(ctx)
	if err != nil || r.Deleted != 1 {
		t.Fatal(r, err)
	}
	check(5)
}

func TestExpiredMessagesRecheck(t *testing.T) {
	c := setup(t)
	ctx, h := t.Context(), c.history
	id := c.message(h.Start, nil)
	paid := uuid.NewString()
	c.billing.err = errors.New("billing offline")
	if r, err := h.CleanMessages(ctx); err == nil || r.Deleted != 0 {
		t.Fatal(err, r)
	}
	c.billing.err = nil
	c.billing.onLookup = func() { c.exec("UPDATE apps SET tenant_id=$1 WHERE id=$2", paid, c.app) }
	if r, err := h.CleanMessages(ctx); err != nil || r.Deleted != 0 {
		t.Fatal(err, r)
	}
	c.billing.eligible[c.billing.protected] = -1
	for _, target := range []string{paid, c.billing.protected} {
		c.exec("UPDATE apps SET tenant_id=$1 WHERE id=$2", target, c.app)
		if r, err := h.CleanMessages(ctx); err != nil || r.Deleted != 0 {
			t.Fatal(err, r)
		}
	}
	c.exec("UPDATE apps SET tenant_id=$1 WHERE id=$2", c.tenant, c.app)
	c.billing.onLookup = func() { c.exec("UPDATE messages SET created_at=$1 WHERE id=$2", h.Before, id) }
	if r, err := h.CleanMessages(ctx); err != nil || r.Deleted != 0 {
		t.Fatal(err, r)
	}
	c.count(1, "messages", "id=$1", id)
}

func TestExpiredMessagesConcurrentRollback(t *testing.T) {
	ctx := t.Context()
	c := setup(t)
	h := c.history
	h.Batch = 7
	h.MaxInterval = time.Millisecond
	h.Policy, _ = commercial.NewHistoryPolicy(ctx, "ENTERPRISE", nil, 21)
	for range 67 {
		c.message(h.Start, nil)
	}
	c.exec("INSERT INTO message_chains(message_id,type) SELECT id,'test' FROM messages")
	c.exec(`CREATE FUNCTION cancel_expiry() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`)
	c.exec("CREATE TRIGGER prevent_expiry BEFORE DELETE ON messages FOR EACH ROW EXECUTE FUNCTION cancel_expiry()")
	if r, err := h.CleanMessages(ctx); err == nil || r.Deleted != 0 {
		t.Fatal(err, r)
	}
	c.count(67, "message_chains", "true")
	c.exec("DROP TRIGGER prevent_expiry ON messages")
	var wg sync.WaitGroup
	results := make(chan int64, 8)
	for range cap(results) {
		wg.Go(func() {
			r, err := h.CleanMessages(ctx)
			if err != nil {
				t.Error(err)
			}
			results <- r.Deleted
		})
	}
	wg.Wait()
	close(results)
	var total int64
	for n := range results {
		total += n
	}
	if total != 67 {
		t.Fatal(total)
	}
	c.count(0, "message_chains", "true")
	c.count(0, "messages", "true")
}
