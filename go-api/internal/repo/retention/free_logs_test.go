package retention_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

func TestFreeLogs(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	store := blob.Local{Root: t.TempDir()}
	h := retention.FreeLogs{Pool: c.pool, Policy: c.history.Policy, Before: c.history.Before, Backups: store, Batch: 2}
	run := c.run("succeeded", c.history.Start)
	other := c.run("running", c.history.Start)
	c.historyRows()
	c.exec("UPDATE workflow_app_logs SET created_at=$1", c.history.Start)
	c.exec("UPDATE workflow_node_executions SET created_at=$1", c.history.Start)
	for i := range 3 {
		c.message(c.history.Start.Add(time.Duration(i)*time.Minute), run)
	}
	c.message(c.history.Start, other)
	c.message(h.Before, nil)
	c.exec("UPDATE conversations SET updated_at=$1", c.history.Start)
	c.exec(`INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,updated_at)VALUES($1,'advanced-chat','empty','{}','normal','api',$2)`, c.app, c.history.Start)
	c.exec("INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,from_source) SELECT app_id,conversation_id,id,'like','api' FROM messages")
	c.exec("INSERT INTO message_chains(message_id,type) SELECT id,'test' FROM messages")
	c.exec(`INSERT INTO message_agent_thoughts(message_id,"position",created_by_role,created_by) SELECT id,1,'account',gen_random_uuid() FROM messages`)
	c.exec(`INSERT INTO message_files(message_id,type,transfer_method,created_by_role,created_by) SELECT id,'image','local_file','account',gen_random_uuid() FROM messages`)
	c.exec(`INSERT INTO dataset_retriever_resources(message_id,"position",dataset_id,dataset_name,document_name,content,retriever_from,created_by) SELECT id,1,gen_random_uuid(),'db','name','text','dev',gen_random_uuid() FROM messages`)
	for _, tenant := range []string{uuid.NewString(), c.billing.protected} {
		if r, err := h.Clean(ctx, tenant); err != nil || !r.Ineligible {
			t.Fatal(r, err)
		}
	}
	h.Dry = true
	r, err := h.Clean(ctx, c.tenant)
	if err != nil || r.Matched != 7 || r.Related != 15 || r.Files != 0 || r.Deleted != 0 {
		t.Fatal(r, err)
	}
	c.count(5, "messages", "true")
	h.Dry = false
	r, err = h.Clean(ctx, c.tenant)
	if err != nil || r.Deleted != 7 || r.Files != 16 || r.Related != 15 {
		t.Fatal(r, err)
	}
	for _, name := range []string{"messages", "message_files", "message_chains", "message_feedbacks", "message_agent_thoughts", "dataset_retriever_resources"} {
		c.count(2, name, "true")
	}
	for _, name := range []string{"conversations", "workflow_app_logs", "workflow_node_executions", "workflow_runs", "go_workflow_jobs"} {
		c.count(1, name, "true")
	}
	keys, err := store.ListTree(ctx, "free_plan_tenant_expired_logs/"+c.tenant)
	if err != nil || len(keys) != 16 {
		t.Fatal(keys, err)
	}
	total := 0
	for _, key := range keys {
		data, err := store.Read(ctx, key, 1<<20)
		var records []map[string]any
		if err != nil || !strings.HasSuffix(key, ".json") || json.Unmarshal(data, &records) != nil || len(records) > 2 {
			t.Fatal(key, err)
		}
		for _, row := range records {
			if row["id"] == other || row["workflow_run_id"] == other {
				t.Fatal("active workflow backed up")
			}
		}
		total += len(records)
	}
	if total != 22 {
		t.Fatal(total)
	}
	if r, err := h.Clean(ctx, c.tenant); err != nil || r.Deleted != 0 {
		t.Fatal(r, err)
	}
}

type interruptLogBackup struct {
	blob.Local
	hook        func()
	fail, alter bool
}

func (s interruptLogBackup) Read(ctx context.Context, key string, n int64) ([]byte, error) {
	s.hook()
	if s.fail {
		return nil, io.ErrUnexpectedEOF
	}
	body, err := s.Local.Read(ctx, key, n)
	if err == nil && s.alter {
		body[0] = '!'
	}
	return body, err
}

func TestFreeLogRecheck(t *testing.T) {
	for _, failure := range []string{"storage", "damaged", "plan", "related", "hidden", "task"} {
		t.Run(failure, func(t *testing.T) {
			c := setup(t)
			id := c.message(c.history.Start, nil)
			store := interruptLogBackup{Local: blob.Local{Root: t.TempDir()}, fail: failure == "storage", alter: failure == "damaged", hook: func() {
				if c.pool.Stat().AcquiredConns() != 0 {
					t.Fatal("retained a connection across object storage I/O")
				}
				switch failure {
				case "plan":
					delete(c.billing.eligible, c.tenant)
				case "related":
					c.exec("INSERT INTO message_chains(message_id,type) VALUES($1,'changed')", id)
				case "hidden":
					c.exec("UPDATE messages SET message_tokens=100")
				case "task":
					c.exec("INSERT INTO go_message_tasks(task_id,tenant_id,app_id,message_id,expires_at)VALUES(gen_random_uuid(),$1,$2,$3,now()+interval '1 hour')", c.tenant, c.app, id)
				}
			}}
			h := retention.FreeLogs{Pool: c.pool, Policy: c.history.Policy, Before: c.history.Before, Backups: store, Batch: 1}
			r, err := h.Clean(t.Context(), c.tenant)
			if err == nil || r.Deleted != 0 || failure == "storage" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal(r, err)
			}
			c.count(1, "messages", "true")
		})
	}
}

func TestFreeLogPreviewEmptyConversations(t *testing.T) {
	c := setup(t)
	ctx := t.Context()
	c.exec("UPDATE conversations SET updated_at=$1", c.history.Start)
	for range 3 {
		c.message(c.history.Start, nil)
	}
	h := retention.FreeLogs{Pool: c.pool, Policy: c.history.Policy, Before: c.history.Before, Backups: blob.Local{Root: t.TempDir()}, Batch: 1, Dry: true}
	r, err := h.Clean(ctx, c.tenant)
	if err != nil || r.Matched != 4 || r.Deleted != 0 {
		t.Fatal(r, err)
	}
	c.count(1, "conversations", "true")
	h.Dry = false
	r, err = h.Clean(ctx, c.tenant)
	if err != nil || r.Deleted != 4 {
		t.Fatal(r, err)
	}
	c.count(0, "conversations", "true")
}
