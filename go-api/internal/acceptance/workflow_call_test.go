package acceptance_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type callRunFixture struct {
	monitorFixture
	run, execution, attempt, parent, call, preview, nodes string
}

func callRunSetup(t *testing.T) callRunFixture {
	t.Helper()
	m := monitorSetup(t)
	f := callRunFixture{monitorFixture: m, run: uuid.NewString(), execution: uuid.NewString(), attempt: uuid.NewString(), parent: uuid.NewString(), call: "11111111-1111-4111-8111-111111111111"}
	f.preview = "apps/" + f.flow + "/workflow-runs/" + f.run + "/agent-call-statuses"
	f.nodes = "apps/" + f.flow + "/workflow-app-logs/" + f.run + "/agent-call-node-executions"
	f.exec(`INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','draft','{}','{}',$4,now())`, f.workflow, f.Tenant, f.flow, f.Account)
	f.exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'workflow','debugging','draft','stopped','account',$5)`, f.run, f.Tenant, f.flow, f.workflow, f.Account)
	f.exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,node_execution_id)
 VALUES($1,$2,$3,$4,$5,'workflow-run',2,'n','agent','Writer','stopped','account',$6,$7)`, f.execution, f.Tenant, f.flow, f.workflow, f.run, f.Account, strings.ToUpper(strings.ReplaceAll(f.attempt, "-", "")))
	f.exec(`INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at,workflow_run_id,parent_node_execution_id)
 VALUES($1,$2,$3,$4,$5,'account',$6,'workflow',now(),$4,$7)`, f.parent, f.Tenant, f.flow, f.run, f.agent, f.Account, f.attempt)
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,stop_requested_at,terminal_at,log_input)
 VALUES($1,$2,$3,$4,'dify',$5,'call1','a','stopped','[]',now(),'2026-05-02 10:20:30.123','2026-05-02 10:20:32','{"task":"private prompt"}')`, f.call, f.Tenant, f.parent, f.run, f.agent)
	return f
}

func TestWorkflowCallPreview(t *testing.T) {
	f := callRunSetup(t)
	const second = "22222222-2222-4222-8222-222222222222"
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,stop_confirmed_at)
 VALUES($1,$2,$3,$4,'dify',$5,'call2','b','stopped','[]',now(),'2026-05-02 10:20:31')`, second, f.Tenant, f.parent, f.run, f.agent)
	resp := f.read(f.preview)
	resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatal(resp.Status, resp.Header)
	}
	page := f.JSON("GET", f.preview+"?limit=1", nil, 200)
	rows := page["items"].([]any)
	if len(rows) != 1 || page["next_call_id"] != f.call || page["workflow_run_id"] != f.run {
		t.Fatal(page)
	}
	r := rows[0].(object)
	if len(r) != 8 || r["status"] != "stop_unconfirmed" || r["stop_requested_at"] != "2026-05-02T10:20:30.123000Z" || r["stop_confirmed_at"] != nil || r["terminal_at"] != "2026-05-02T10:20:32Z" || r["node_execution_id"] != f.execution || r["graph_node_execution_id"] != strings.ToUpper(strings.ReplaceAll(f.attempt, "-", "")) {
		t.Fatal(r)
	}
	last := f.JSON("GET", f.preview+"?limit=1&after_call_id="+f.call, nil, 200)
	if row := last["items"].([]any)[0].(object); last["next_call_id"] != nil || row["call_id"] != second || row["status"] != "stopped" || row["stop_confirmed_at"] == nil {
		t.Fatal(last)
	}
	f.JSON("GET", f.preview+"?after_call_id="+f.message, nil, 404)
	for _, bad := range []string{"limit=0", "limit=101", "after_call_id=", "after_call_id=bad", "include_input=true"} {
		f.JSON("GET", f.preview+"?"+bad, nil, 400)
	}
	f.JSON("GET", f.nodes, nil, 404)
	f.exec(`UPDATE agent_call_parent_runs SET parent_call_id=gen_random_uuid() WHERE id=$1`, f.parent)
	if got := f.JSON("GET", f.preview, nil, 200); len(got["items"].([]any)) != 0 {
		t.Fatal(got)
	}
	f.JSON("GET", f.preview+"?after_call_id="+f.call, nil, 404)
	f.exec(`UPDATE workflow_runs SET created_by=gen_random_uuid() WHERE id=$1`, f.run)
	f.JSON("GET", f.preview, nil, 404)
}

func (f callRunFixture) publish() {
	f.exec(`UPDATE workflows SET version='release:1' WHERE id=$1`, f.workflow)
	f.exec(`UPDATE workflow_runs SET version='release:1',triggered_from='app-run' WHERE id=$1`, f.run)
	f.exec(`INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'service-api','account',created_by FROM workflow_runs WHERE id=$1`, f.run)
}

func TestWorkflowCallLogNodes(t *testing.T) {
	f := callRunSetup(t)
	f.publish()
	f.JSON("GET", f.preview, nil, 404)
	check := func(n int) {
		t.Helper()
		rows := f.JSON("GET", f.nodes, nil, 200)["data"].([]any)
		if len(rows) != n {
			t.Fatal(n, rows)
		}
		if n == 1 {
			row := rows[0].(object)
			if len(row) != 3 || row["node_execution_id"] != f.execution || row["node_id"] != "n" || row["title"] != "Writer" {
				t.Fatal(row)
			}
		}
	}
	check(1)
	f.exec(`UPDATE agent_call_parent_runs SET parent_node_execution_id=$1 WHERE id=$2`, f.execution, f.parent)
	f.exec(`UPDATE workflow_node_executions SET node_execution_id=NULL WHERE id=$1`, f.execution)
	check(1)
	f.exec(`UPDATE agent_calls SET root_run_id=gen_random_uuid() WHERE id=$1`, f.call)
	check(0)
	f.exec(`UPDATE workflow_app_logs SET tenant_id=gen_random_uuid() WHERE workflow_run_id=$1`, f.run)
	f.JSON("GET", f.nodes, nil, 404)
}

func TestWorkflowCallChatflowTurn(t *testing.T) {
	f := callRunSetup(t)
	f.publish()
	guest, member, conv, msg := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.exec(`UPDATE apps SET mode='advanced-chat' WHERE id=$1`, f.flow)
	f.exec(`UPDATE workflows SET type='chat' WHERE id=$1`, f.workflow)
	f.exec(`UPDATE workflow_runs SET type='chat',created_by_role='end_user',created_by=$2 WHERE id=$1`, f.run, guest)
	f.exec(`UPDATE workflow_node_executions SET created_by_role='end_user',created_by=$2 WHERE id=$1`, f.execution, guest)
	f.exec(`UPDATE agent_call_parent_runs SET principal_kind='end_user',principal_id=$2 WHERE id=$1`, f.parent, guest)
	f.JSON("GET", f.nodes, nil, 404)
	f.exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id,account_id)
 VALUES($1,$3,$4,'browser','guest',NULL),($2,$3,$4,'browser','mapped',$5)`, guest, member, f.Tenant, f.flow, f.Account)
	f.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,invoke_from,from_end_user_id)
 VALUES($1,$2,'advanced-chat','Guest','{}','normal','api','web-app',$3)`, conv, f.flow, member)
	f.exec(`INSERT INTO messages(id,app_id,conversation_id,app_mode,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,invoke_from,from_end_user_id,workflow_run_id)
 VALUES($1,$2,$3,'advanced-chat','{}','chat','[]',0,'done',0,'USD','api','web-app',$4,$5)`, msg, f.flow, conv, guest, f.run)
	if rows := f.JSON("GET", f.nodes, nil, 200)["data"].([]any); len(rows) != 1 {
		t.Fatal(rows)
	}
	f.exec(`UPDATE agent_call_parent_runs SET principal_id=$2 WHERE id=$1`, f.parent, member)
	if rows := f.JSON("GET", f.nodes, nil, 200)["data"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	f.exec(`UPDATE messages SET invoke_from='service-api' WHERE id=$1`, msg)
	f.JSON("GET", f.nodes, nil, 404)
	f.exec(`UPDATE messages SET invoke_from='web-app' WHERE id=$1`, msg)
	f.exec(`INSERT INTO messages(app_id,conversation_id,app_mode,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,invoke_from,from_end_user_id,workflow_run_id)
 SELECT app_id,conversation_id,app_mode,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,invoke_from,from_end_user_id,workflow_run_id FROM messages WHERE id=$1`, msg)
	f.JSON("GET", f.nodes, nil, 404)
}

func (f callRunFixture) read(path string) *http.Response {
	f.T.Helper()
	req, err := http.NewRequestWithContext(f.T.Context(), "GET", f.URL+"/console/api/"+path, nil)
	if err != nil {
		f.T.Fatal(err)
	}
	for _, c := range f.Client.Jar.Cookies(req.URL) {
		if c.Name == "csrf_token" {
			req.Header.Set("X-CSRF-Token", c.Value)
		}
	}
	resp, err := f.Client.Do(req)
	if err != nil {
		f.T.Fatal(err)
	}
	return resp
}

func (f callRunFixture) delivery() string {
	f.T.Helper()
	id := uuid.NewString()
	if err := os.MkdirAll(filepath.Join(f.dir, "storage", "tools"), 0700); err != nil {
		f.T.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "storage", "tools", id), []byte("file"), 0600); err != nil {
		f.T.Fatal(err)
	}
	f.exec(`INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size)
 VALUES($1,$2,$3,$4,'text/plain','original',4)`, id, f.Account, f.Tenant, "tools/"+id)
	f.exec(`INSERT INTO agent_call_files(id,tenant_id,call_id,file_id,name,mime_type,size,created_at)
 VALUES(gen_random_uuid(),$1,$2,$3,'文件 x+.txt','text/plain',4,now())`, f.Tenant, f.call, id)
	return id
}

func (f callRunFixture) download(path string) {
	f.T.Helper()
	res := f.read(path)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || string(data) != "file" {
		f.T.Fatal(res.Status, string(data), err)
	}
	for key, want := range map[string]string{"Content-Disposition": "attachment; filename*=UTF-8''%E6%96%87%E4%BB%B6%20x%2B.txt", "Content-Type": "application/octet-stream", "Content-Length": "4", "X-Content-Type-Options": "nosniff", "Cache-Control": "private, no-store"} {
		if got := res.Header.Get(key); got != want {
			f.T.Fatal(key, got)
		}
	}
}

func TestWorkflowCallFiles(t *testing.T) {
	f := callRunSetup(t)
	id := f.delivery()
	suffix := "/agent-calls/" + f.call + "/files/" + id
	draft := "apps/" + f.flow + "/workflows/draft/nodes/n/last-run/" + f.execution + suffix
	published := "apps/" + f.flow + "/workflow-app-logs/" + f.run + suffix
	f.download(draft)
	f.JSON("GET", strings.Replace(draft, "/n/", "/other/", 1), nil, 404)
	f.JSON("GET", published, nil, 403)
	f.exec(`UPDATE agent_call_parent_runs SET principal_id=gen_random_uuid() WHERE id=$1`, f.parent)
	f.JSON("GET", draft, nil, 403)
	f.exec(`UPDATE agent_call_parent_runs SET principal_id=$2 WHERE id=$1`, f.parent, f.Account)
	f.publish()
	f.JSON("GET", draft, nil, 404)
	f.download(published)
	f.exec(`UPDATE agent_calls SET target_kind='temporary' WHERE id=$1`, f.call)
	f.download(published)
	f.JSON("GET", strings.Replace(published, id, uuid.NewString(), 1), nil, 403)
	f.exec(`UPDATE tool_files SET user_id=gen_random_uuid() WHERE id=$1`, id)
	f.JSON("GET", published, nil, 403)
	f.exec(`UPDATE tool_files SET user_id=$2 WHERE id=$1`, id, f.Account)
	if err := os.Remove(filepath.Join(f.dir, "storage", "tools", id)); err != nil {
		t.Fatal(err)
	}
	if got := f.JSON("GET", published, nil, 404); got["message"] != "file_deleted" {
		t.Fatal(got)
	}
	f.exec(`DELETE FROM tool_files WHERE id=$1`, id)
	if got := f.JSON("GET", published, nil, 404); got["message"] != "file_deleted" {
		t.Fatal(got)
	}
}

func (f callRunFixture) messageParent() string {
	root := domain.AgentMessageLaunch(f.app, f.message)
	f.exec(`INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at,conversation_id)
 VALUES($1,$2,$3,$1,$4,'account',$5,'agent_app',now(),$6)`, root, f.Tenant, f.app, f.agent, f.Account, f.conversation)
	f.exec(`UPDATE agent_calls SET parent_run_id=$2,root_run_id=$2 WHERE id=$1`, f.call, root)
	return "agent/" + f.agent + "/logs/" + f.conversation + "/messages/" + f.message + "/agent-calls"
}

func (f callRunFixture) nativeParent() string {
	native := uuid.NewString()
	f.exec(`UPDATE agent_calls SET execution_ref=$2 WHERE id=$1`, f.message, native)
	f.exec(`UPDATE messages SET message_metadata=jsonb_build_object('agent_call',jsonb_build_object(
 'call_id',k.id,'context_id',k.context_id,'parent_run_id',k.parent_run_id,'root_run_id',k.root_run_id,
 'snapshot_id',k.snapshot_id,'native_run_id',k.execution_ref))::text FROM agent_calls k WHERE messages.id=k.id AND k.id=$1`, f.message)
	f.exec(`INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at,conversation_id,parent_call_id,native_run_id)
 SELECT id,tenant_id,$2,root_run_id,$3,'account',$4,'agent_app',now(),context_id,id,$5 FROM agent_calls WHERE id=$1`, f.message, f.app, f.agent, f.Account, native)
	f.exec(`UPDATE agent_calls child SET parent_run_id=k.id,root_run_id=k.root_run_id FROM agent_calls k WHERE child.id=$1 AND k.id=$2`, f.call, f.message)
	return "agent/" + f.agent + "/logs/agent-calls/" + f.message
}

func TestWorkflowCallAgentFiles(t *testing.T) {
	f := callRunSetup(t)
	id := f.delivery()
	suffix := "/" + f.call + "/files/" + id
	message := f.messageParent() + suffix
	f.download(message)
	f.JSON("GET", strings.Replace(message, f.conversation, uuid.NewString(), 1), nil, 403)
	native := f.nativeParent() + "/children" + suffix
	f.JSON("GET", message, nil, 403)
	f.download(native)
	f.exec(`UPDATE agent_calls SET snapshot_id='different' WHERE id=$1`, f.message)
	f.JSON("GET", native, nil, 404)
	f.exec(`UPDATE agent_calls SET snapshot_id=NULL WHERE id=$1`, f.message)
	f.exec(`UPDATE agent_call_parent_runs SET native_run_id=gen_random_uuid() WHERE id=$1`, f.message)
	f.JSON("GET", native, nil, 404)
}
