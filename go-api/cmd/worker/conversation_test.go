package main

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	chat "github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	conversation "github.com/langgenius/dify/go-api/internal/conversation/repo"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type removalCase struct {
	t                                                  *testing.T
	pool                                               *pgxpool.Pool
	store                                              conversation.Store
	files                                              *knowledge.Store
	tenant, app, actor, id, live, message, form, token string
	job                                                conversation.Deletion
}

func (r *removalCase) exec(sql string, args ...any) {
	r.t.Helper()
	pgtest.Exec(r.t, r.pool, sql, args...)
}
func (r *removalCase) check(sql string, args ...any) {
	r.t.Helper()
	var ok bool
	if err := r.pool.QueryRow(r.t.Context(), "SELECT "+sql, args...).Scan(&ok); err != nil || !ok {
		r.t.Fatal(sql, err)
	}
}
func (r *removalCase) claim() {
	r.t.Helper()
	d, err := r.store.ClaimDeletion(r.t.Context())
	if err != nil || d == nil || d.Conversation != r.id {
		r.t.Fatal(d, err)
	}
	r.job = *d
}
func newRemovalCase(t *testing.T) *removalCase {
	pool := pgtest.Open(t)
	r := &removalCase{t: t, pool: pool, store: conversation.Store{Pool: pool}, files: &knowledge.Store{Pool: pool, Objects: blob.Local{Root: t.TempDir()}},
		tenant: uuid.NewString(), app: uuid.NewString(), actor: uuid.NewString(), id: uuid.NewString(), live: uuid.NewString(), message: uuid.NewString(), form: uuid.NewString(), token: uuid.NewString()}
	r.exec("INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'sample','advanced-chat',true,true)", r.app, r.tenant)
	r.exec("INSERT INTO end_users(id,tenant_id,app_id,type,session_id) VALUES($1,$2,$3,'api','test')", r.actor, r.tenant, r.app)
	r.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,is_deleted,from_end_user_id)
        VALUES($1,$2,'advanced-chat','removed','{}','normal','api',true,$3),($4,$2,'advanced-chat','live','{}','normal','api',false,$3)`, r.id, r.app, r.actor, r.live)
	r.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,from_end_user_id)
        VALUES($1,$2,$3,'{}','question','[]',0,'answer',0,'USD','api',$4),
        (gen_random_uuid(),$2,$5,'{}','question','[]',0,'other',0,'USD','api',$4)`, r.message, r.app, r.id, r.actor, r.live)
	if err := r.store.RecoverDeletions(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	r.claim()
	return r
}

func (r *removalCase) createForm() {
	delivery, recipient := uuid.NewString(), uuid.NewString()
	r.exec(`INSERT INTO human_input_forms(id,tenant_id,app_id,conversation_id,form_kind,node_id,form_definition,rendered_content,status,expiration_time)
        VALUES($1,$2,$3,$4,'runtime','input','{}','form','waiting',now()+interval '1 hour')`, r.form, r.tenant, r.app, r.id)
	r.exec("INSERT INTO human_input_form_deliveries(id,form_id,delivery_method_type,channel_payload) VALUES($1,$2,'webapp','{}')", delivery, r.form)
	r.exec("INSERT INTO human_input_form_recipients(id,form_id,delivery_id,recipient_type,recipient_payload,access_token) VALUES($1,$2,$3,'email_member','{}','test')", recipient, r.form, delivery)
	r.exec("INSERT INTO human_input_form_upload_tokens(id,tenant_id,app_id,form_id,recipient_id,token) VALUES($1,$2,$3,$4,$5,'test')", r.token, r.tenant, r.app, r.form, recipient)
}

func (r *removalCase) upload(role string) (string, string) {
	id := uuid.NewString()
	key := "upload_files/" + r.tenant + "/" + id + ".txt"
	r.exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by,created_by_role)
     VALUES($1,$2,$3,$4,'form',1,'txt',$5,$6)`, id, r.tenant, r.files.Objects.Kind(), key, r.actor, role)
	if err := r.files.Objects.Create(r.t.Context(), key, []byte("x")); err != nil {
		r.t.Fatal(err)
	}
	return id, key
}

const attachUpload = `INSERT INTO human_input_form_upload_files(id,tenant_id,app_id,form_id,upload_file_id,upload_token_id)
 VALUES(gen_random_uuid(),$1,$2,$3,$4,$5)`

func TestConversationDetach(t *testing.T) {
	ctx := t.Context()
	r := newRemovalCase(t)
	r.createForm()
	r.exec("INSERT INTO message_chains(message_id,type) VALUES($1,'tool')", r.message)
	r.exec(`INSERT INTO message_agent_thoughts(message_id,"position",created_by_role,created_by) VALUES($1,1,'end_user',$2)`, r.message, r.actor)
	r.exec("INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,from_source) VALUES($1,$2,$3,'like','api')", r.app, r.id, r.message)
	r.exec("INSERT INTO workflow_conversation_variables(id,conversation_id,app_id,data) VALUES(gen_random_uuid(),$1,$2,'{}')", r.id, r.app)
	r.exec("INSERT INTO tool_conversation_variables(user_id,tenant_id,conversation_id,variables_str) VALUES($1,$2,$3,'{}')", r.actor, r.tenant, r.id)
	r.exec("INSERT INTO agent_debug_conversations(tenant_id,agent_id,app_id,account_id,conversation_id) VALUES($1,gen_random_uuid(),$2,$3,$4)", r.tenant, r.app, r.actor, r.id)
	account, a := r.upload("account")
	shared, _ := r.upload("account")
	for _, id := range []string{account, shared} {
		r.exec(attachUpload, r.tenant, r.app, r.form, id, r.token)
	}
	r.exec(`INSERT INTO message_files(message_id,type,transfer_method,created_by_role,created_by,upload_file_id)
      SELECT id,'document','local_file','end_user',$1,$2 FROM messages WHERE conversation_id=$3`, r.actor, shared, r.live)
	tool := "tools/" + r.tenant + "/result.txt"
	r.exec(`INSERT INTO tool_files(user_id,tenant_id,conversation_id,file_key,mimetype,name,size)
      VALUES($1,$2,$3,$4,'text/plain','result.txt',1),($1,$2,$5,'kept','text/plain','control.txt',1)`, r.actor, r.tenant, r.id, tool, r.live)
	late, b := r.upload("end_user")
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SELECT id FROM human_input_forms WHERE id=$1 FOR SHARE", r.form); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, attachUpload, r.tenant, r.app, r.form, late, r.token); err != nil {
		t.Fatal(err)
	}
	type result struct {
		keys []string
		err  error
	}
	done := make(chan result, 1)
	go func() { k, e := r.store.DetachDeletion(ctx, r.job, r.files); done <- result{k, e} }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var blocked bool
		if err = r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database()
            AND wait_event_type='Lock' AND query LIKE '%LockConversationForms%')`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case v := <-done:
			t.Fatal("bypassed publisher", v.err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("missing form lock")
		}
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	got := <-done
	slices.Sort(got.keys)
	want := []string{tool, a, b}
	slices.Sort(want)
	if got.err != nil || !slices.Equal(got.keys, want) {
		t.Fatal(got.err, got.keys, want)
	}
	r.check("count(*)=1 AND bool_and(id=$1) FROM conversations", r.live)
	r.check("count(*)=1 AND bool_and(conversation_id=$1) FROM messages", r.live)
	r.check("count(*)=1 AND bool_and(id=$1) FROM upload_files", shared)
	r.check("count(*)=1 AND bool_and(conversation_id=$1) FROM tool_files", r.live)
	for _, table := range []string{"human_input_forms", "human_input_form_deliveries", "human_input_form_recipients", "human_input_form_upload_tokens", "human_input_form_upload_files", "message_agent_thoughts", "message_feedbacks", "message_chains", "workflow_conversation_variables", "tool_conversation_variables", "agent_debug_conversations"} {
		r.check("count(*)=0 FROM " + table)
	}
	if _, err = r.files.Objects.Size(ctx, b); err != nil {
		t.Fatal("object deleted before metadata committed", err)
	}
	previous := r.job
	r.exec("UPDATE go_conversation_deletions SET available_at=now()")
	r.claim()
	if _, err = r.store.DetachDeletion(ctx, previous, r.files); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	keys, err := r.store.DetachDeletion(ctx, r.job, r.files)
	slices.Sort(keys)
	if err != nil || !slices.Equal(keys, want) {
		t.Fatal("lost receipt", err, keys)
	}
	if err = r.store.FinishDeletion(ctx, r.job, true); err != nil {
		t.Fatal(err)
	}
}

func TestConversationDetachGuards(t *testing.T) {
	ctx := t.Context()
	r := newRemovalCase(t)
	r.createForm()
	run := uuid.NewString()
	r.exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
        VALUES($1,$2,$3,gen_random_uuid(),'chat','app-run','1','paused','end_user',$4)`, run, r.tenant, r.app, r.actor)
	r.exec("UPDATE messages SET workflow_run_id=$1 WHERE id=$2", run, r.message)
	r.exec(`INSERT INTO go_workflow_jobs(run_id,tenant_id,app_id,task_id,payload,state)
        VALUES($1,$2,$3,gen_random_uuid(),'{}','paused')`, run, r.tenant, r.app)
	r.exec(`INSERT INTO go_message_tasks(task_id,tenant_id,app_id,message_id,expires_at)
        VALUES(gen_random_uuid(),$1,$2,$3,now()+interval '10 minutes')`, r.tenant, r.app, r.message)
	forged := r.job
	forged.Tenant = uuid.NewString()
	if _, err := r.store.DetachDeletion(ctx, forged, r.files); !errors.Is(err, domain.ErrChanged) {
		t.Fatal("wrong tenant", err)
	}
	r.check("NOT stopping FROM go_message_tasks")
	if keys, err := r.store.DetachDeletion(ctx, r.job, r.files); !errors.Is(err, domain.ErrChanged) || keys != nil {
		t.Fatal("cleared active run", err, keys)
	}
	r.check("stopping FROM go_message_tasks")
	r.check("stop_requested_at IS NOT NULL AND status='scheduled' FROM workflow_runs")
	r.check("state='ready' FROM go_workflow_jobs")
	r.check("object_keys IS NULL FROM go_conversation_deletions")
	r.check("count(*)=1 FROM human_input_forms")
	r.exec("UPDATE go_workflow_jobs SET state='finished'")
	r.exec("UPDATE go_message_tasks SET expires_at=now()-interval '1 minute'")
	r.exec("ALTER TABLE go_conversation_deletions ADD CONSTRAINT reject_stage CHECK (object_keys IS NULL)")
	if keys, err := r.store.DetachDeletion(ctx, r.job, r.files); err == nil || keys != nil {
		t.Fatal("lost receipt", err, keys)
	}
	r.check("count(*)=1 FROM human_input_forms")
	r.check("count(*)=1 FROM go_message_tasks")
	r.check("count(*)=2 FROM messages")
	r.check("count(*)=2 FROM conversations")
	r.exec("ALTER TABLE go_conversation_deletions DROP CONSTRAINT reject_stage")
	r.exec("UPDATE conversations SET is_deleted=false WHERE id=$1", r.id)
	if keys, err := r.store.DetachDeletion(ctx, r.job, r.files); err != nil || len(keys) != 0 {
		t.Fatal("restored owner", err, keys)
	}
	r.check("count(*)=1 FROM human_input_forms")
	r.check("count(*)=2 FROM messages")
	r.check("count(*)=2 FROM conversations")
	if err := r.store.FinishDeletion(ctx, r.job, true); err != nil {
		t.Fatal(err)
	}
}

func TestConversationDetachForeignTool(t *testing.T) {
	r := newRemovalCase(t)
	key := "tools/" + uuid.NewString() + "/foreign.txt"
	r.exec("INSERT INTO tool_files(user_id,tenant_id,conversation_id,file_key,mimetype,name,size) VALUES($1,$2,$3,$4,'text/plain','result.txt',1)", r.actor, r.tenant, r.id, key)
	if keys, err := r.store.DetachDeletion(t.Context(), r.job, r.files); !errors.Is(err, domain.ErrInvalid) || keys != nil {
		t.Fatal("foreign tool was detached", err)
	}
	r.check("count(*)=1 FROM tool_files")
	r.check("count(*)=2 FROM conversations")
	r.check("count(*)=2 FROM messages")
	r.check("object_keys IS NULL FROM go_conversation_deletions")
}

type interruptedDelete struct {
	blob.Store
	removed int
}

func (s *interruptedDelete) Remove(ctx context.Context, key string) error {
	if s.removed > 0 {
		return fs.ErrPermission
	}
	if err := s.Store.Remove(ctx, key); err != nil {
		return err
	}
	s.removed++
	return nil
}

func TestConversationDeletionRestart(t *testing.T) {
	r := newRemovalCase(t)
	ctx := t.Context()
	store := &interruptedDelete{Store: r.files.Objects}
	keys := []string{"tools/" + r.tenant + "/a.txt", "tools/" + r.tenant + "/b.txt"}
	for _, key := range keys {
		if err := store.Create(ctx, key, []byte(key)); err != nil {
			t.Fatal(err)
		}
		r.exec("INSERT INTO tool_files(user_id,tenant_id,conversation_id,file_key,mimetype,name,size) VALUES($1,$2,$3,$4,'text/plain','result.txt',1)", r.actor, r.tenant, r.id, key)
	}
	r.exec("UPDATE go_conversation_deletions SET available_at=now()")
	s := &chat.Service{Store: r.store}
	if ok, err := s.DeleteNext(ctx, r.files, store); !ok || !errors.Is(err, fs.ErrPermission) || store.removed != 1 {
		t.Fatal("expected interrupted cleanup", ok, err)
	}
	r.check("count(*)=1 AND bool_and(id=$1) FROM conversations", r.live)
	r.check("count(*)=0 FROM tool_files")
	r.check("cardinality(object_keys)=2 AND available_at>now() AND lease IS NULL FROM go_conversation_deletions")
	r.exec("DELETE FROM apps")
	r.exec("UPDATE go_conversation_deletions SET available_at=now()")
	restarted := &chat.Service{Store: conversation.Store{Pool: r.pool}}
	if ok, err := restarted.DeleteNext(ctx, r.files, store.Store); !ok || err != nil {
		t.Fatal(ok, err)
	}
	r.check("count(*)=0 FROM go_conversation_deletions")
	for _, key := range keys {
		if _, err := store.Size(ctx, key); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("object still present", err)
		}
	}
	if ok, err := restarted.DeleteNext(ctx, r.files, store.Store); ok || err != nil {
		t.Fatal(ok, err)
	}
}
