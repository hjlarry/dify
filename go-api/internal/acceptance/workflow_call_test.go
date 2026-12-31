package acceptance_test

import (
	"io"
	"maps"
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

// spec: agent-v2-workflow-execution/restrict-preview-statuses-to-the-exact-draft-execution
func TestWorkflowCallPreview(t *testing.T) {
	f := callRunSetup(t)
	const second = "22222222-2222-4222-8222-222222222222"
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,stop_confirmed_at)
 VALUES($1,$2,$3,$4,'dify',$5,'call2','b','stopped','[]',now(),'2026-05-02 10:20:31')`, second, f.Tenant, f.parent, f.run, f.agent)
	resp := f.read(f.preview)
	_ = resp.Body.Close()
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
	next := f.preview + "?limit=1&after_call_id=" + f.call
	f.exec("UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", f.Account, f.Tenant)
	f.JSON("GET", next, nil, 403)
	f.exec("UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1 AND tenant_id=$2", f.Account, f.Tenant)
	last := f.JSON("GET", next, nil, 200)
	if row := last["items"].([]any)[0].(object); last["next_call_id"] != nil || row["call_id"] != second || row["status"] != "stopped" || row["stop_confirmed_at"] == nil {
		t.Fatal(last)
	}
	f.JSON("GET", f.preview+"?after_call_id="+f.message, nil, 404)
	for _, bad := range []string{"limit=0", "limit=101", "after_call_id=", "after_call_id=bad", "include_input=true"} {
		f.JSON("GET", f.preview+"?"+bad, nil, 400)
	}
	f.JSON("GET", f.nodes, nil, 404)
	other := f.JSON("POST", "apps", object{"name": "Other", "mode": "workflow"}, 201)["id"].(string)
	f.JSON("GET", strings.Replace(next, f.flow, other, 1), nil, 404)
	f.exec("UPDATE workflow_runs SET tenant_id=gen_random_uuid() WHERE id=$1", f.run)
	f.JSON("GET", next, nil, 404)
	f.exec("UPDATE workflow_runs SET tenant_id=$2 WHERE id=$1", f.run, f.Tenant)
	f.exec(`UPDATE agent_call_parent_runs SET parent_call_id=gen_random_uuid() WHERE id=$1`, f.parent)
	if got := f.JSON("GET", f.preview, nil, 200); len(got["items"].([]any)) != 0 {
		t.Fatal(got)
	}
	f.JSON("GET", f.preview+"?after_call_id="+f.call, nil, 404)
	f.exec("UPDATE agent_call_parent_runs SET parent_call_id=NULL WHERE id=$1", f.parent)
	f.exec(`UPDATE workflow_runs SET created_by=gen_random_uuid() WHERE id=$1`, f.run)
	f.JSON("GET", f.preview, nil, 404)
	f.exec("UPDATE workflow_runs SET created_by=$2 WHERE id=$1", f.run, f.Account)
	f.JSON("GET", next, nil, 200)
	f.publish()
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

// spec: agent-v2-conversation-runtime/reject-unrelated-chatflow-calls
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
	detail := "apps/" + f.flow + "/workflow-app-logs/" + f.run + "/node-executions/" + f.execution + "/agent-calls?call_id=" + f.call
	f.JSON("GET", detail, nil, 200)
	f.exec("UPDATE end_users SET account_id=NULL WHERE id=$1", member)
	f.JSON("GET", f.nodes, nil, 404)
	f.exec("UPDATE end_users SET account_id=$2 WHERE id=$1", member, f.Account)
	f.exec("UPDATE end_users SET tenant_id=$2 WHERE id IN ($1,$3)", guest, uuid.NewString(), member)
	f.JSON("GET", f.nodes, nil, 404)
	f.JSON("GET", detail, nil, 404)
	f.exec("UPDATE end_users SET tenant_id=$2 WHERE id IN ($1,$3)", guest, f.Tenant, member)
	f.JSON("GET", f.nodes, nil, 200)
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
	defer func() { _ = res.Body.Close() }()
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

func TestWorkflowCallInspection(t *testing.T) {
	f := callRunSetup(t)
	id := f.delivery()
	draft := "apps/" + f.flow + "/workflows/draft/nodes/n/last-run/" + f.execution + "/agent-calls"
	const other = "22222222-2222-4222-8222-222222222222"
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,log_input)
 SELECT $1,tenant_id,parent_run_id,root_run_id,'temporary',target_id,'b','b','running','[]',created_at,'{"task":"Title\nrest"}' FROM agent_calls WHERE id=$2`, other, f.call)
	f.exec(`UPDATE agent_calls SET output_file_slots=jsonb_build_array(jsonb_build_object('file_id',$2::text,'variable_name','invoice','variable_type','file','variable_index',0)),
 status='failed',terminal_reason='native_model_provider_timeout',terminal_message_sequence=3,
 log_input='{"task":"public","password":"hidden"}',input_data='{"task":"private"}' WHERE id=$1`, f.call, id)
	f.exec(`UPDATE agent_call_files SET source_url='https://example.test/private/document' WHERE file_id=$1`, id)
	f.exec(`INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,log_payload,created_at)
 VALUES(gen_random_uuid(),$1,$2,1,'supp','a','a','supplement','{"ticket":"secret"}',NULL,now()),
 (gen_random_uuid(),$1,$2,2,'native-progress:a','b','b','progress',NULL,'{"text":"Bearer a"}',now()),
 (gen_random_uuid(),$1,$2,3,'native-progress:b','c','c','progress',NULL,'{"text":"bc123"}',now())`, f.Tenant, f.call)
	first := f.JSON("GET", draft, nil, 200)["page"].(object)
	if len(first["items"].([]any)) != 1 || first["next_call_id"] != nil {
		t.Fatal(first)
	}
	first = f.JSON("GET", draft+"?limit=1&historical=0", nil, 200)["page"].(object)
	if first["next_call_id"] != f.call {
		t.Fatal(first)
	}
	second := f.JSON("GET", draft+"?historical=false&after_call_id="+f.call, nil, 200)["page"].(object)
	if row := second["items"].([]any)[0].(object); row["call_id"] != other || row["task_title"] != "Title" || row["reply_state"] != "pending" {
		t.Fatal(row)
	}
	for _, bad := range []string{"after_sequence=2147483648", "limit=101", "after_call_id=bad", "historical=x", "other=yes", "view=usage_summary&call_id=" + f.call} {
		f.JSON("GET", draft+"?"+bad, nil, 400)
	}
	f.JSON("GET", draft+"?after_call_id="+f.message, nil, 404)
	f.JSON("GET", draft+"?call_id="+f.message, nil, 404)
	detailURL := draft + "?call_id=" + f.call + "&limit=2"
	detail := f.JSON("GET", detailURL, nil, 200)["detail"].(object)
	if detail["last_sequence"] != float64(3) || detail["has_more"] != true || detail["next_sequence"] != float64(2) || detail["input"].(object)["password"] != "[redacted]" || detail["input"].(object)["task"] != "public" || detail["output"].(object)["text"] != "Bearer [redacted]" || detail["error_message"] != detail["status_message"] {
		t.Fatal(detail)
	}
	events := detail["messages"].([]any)
	if len(events) != 2 || events[0].(object)["role"] != "parent" || events[0].(object)["payload"].(object)["ticket"] != "[redacted]" || events[1].(object)["payload"].(object)["text"] != "[redacted]" {
		t.Fatal(events)
	}
	more := f.JSON("GET", detailURL+"&after_sequence=2", nil, 200)["detail"].(object)
	if more["has_more"] != false || more["next_sequence"] != float64(3) || more["messages"].([]any)[0].(object)["payload"].(object)["text"] != "[redacted]" {
		t.Fatal(more)
	}
	file := detail["files"].([]any)[0].(object)
	if file["availability"] != "available" || file["variable_name"] != "invoice" || file["source_url"] != "https://example.test" || file["download_url"] != "/console/api/"+draft+"/"+f.call+"/files/"+id {
		t.Fatal(file)
	}
	f.download(strings.TrimPrefix(file["download_url"].(string), "/console/api/"))
	f.exec(`UPDATE tool_files SET user_id=gen_random_uuid() WHERE id=$1`, id)
	denied := f.JSON("GET", detailURL, nil, 200)["detail"].(object)["files"].([]any)[0].(object)
	if denied["availability"] != "permission_denied" || denied["source_url"] != nil || denied["download_url"] != nil {
		t.Fatal(denied)
	}
	f.publish()
	published := "apps/" + f.flow + "/workflow-app-logs/" + f.run + "/node-executions/" + f.execution + "/agent-calls"
	if got := f.JSON("GET", published, nil, 200); got["workflow"].(object)["run_id"] != f.run || got["page"] == nil {
		t.Fatal(got)
	}
	if usage := f.JSON("GET", published+"?view=usage_summary", nil, 200)["usage_summary"].(object); usage["reported_executions"] != float64(0) || usage["native_tokens"] != nil {
		t.Fatal(usage)
	}
	f.JSON("GET", draft, nil, 404)
}

func TestWorkflowCallAgentInspection(t *testing.T) {
	f := callRunSetup(t)
	msg := f.messageParent()
	if got := f.JSON("GET", msg, nil, 200); len(got["page"].(object)["items"].([]any)) != 1 {
		t.Fatal(got)
	}
	native := f.nativeParent()
	page := f.JSON("GET", native, nil, 200)
	if page["target_execution"].(object)["conversation_id"] != f.conversation || len(page["page"].(object)["items"].([]any)) != 1 {
		t.Fatal(page)
	}
	f.JSON("GET", msg+"?call_id="+f.call, nil, 404)
	f.JSON("GET", strings.Replace(native, "/agent-calls/", "/bad/", 1), nil, 404)
	f.exec(`UPDATE messages SET message_metadata='{}' WHERE id=$1`, f.message)
	f.JSON("GET", native, nil, 404)
}

func (f callRunFixture) publishedCaller() string {
	f.publish()
	f.exec(`UPDATE workflow_agent_node_bindings SET agent_id=$1 WHERE workflow_id=$2 AND node_id='node'`, f.caller, f.workflow)
	f.exec(`UPDATE workflow_node_executions SET node_id='node' WHERE id=$1`, f.execution)
	f.exec(`UPDATE agent_call_parent_runs SET parent_agent_id=$2 WHERE id=$1`, f.parent, f.caller)
	f.exec(`UPDATE agent_call_contexts SET app_id=$2,surface='workflow',workflow_run_id=$3,parent_node_execution_id=$4 WHERE id=$1`, f.conversation, f.flow, f.run, f.attempt)
	f.exec(`UPDATE agent_calls SET parent_run_id=$2,root_run_id=$3,terminal_at=now() WHERE id=$1`, f.message, f.parent, f.run)
	return f.nativeParent()
}

// spec: agent-v2-conversation-runtime/open-the-authorized-calling-record
func TestWorkflowCallNavigation(t *testing.T) {
	f := callRunSetup(t)
	native := f.publishedCaller()
	published := "apps/" + f.flow + "/workflow-app-logs/" + f.run + "/node-executions/" + f.execution + "/agent-calls"
	checkCaller := func(visible bool) {
		t.Helper()
		page := f.JSON("GET", native, nil, 200)
		loc, ok := page["caller_location"].(object)
		if visible != ok || ok && (loc["surface"] != "workflow" || loc["app_id"] != f.flow || loc["workflow_run_id"] != f.run || loc["node_execution_id"] != f.execution || loc["node_id"] != "node" || loc["call_id"] != f.message) {
			t.Fatal(visible, page)
		}
	}
	checkCaller(true)
	f.exec(`UPDATE workflow_agent_node_bindings SET workflow_version='other' WHERE workflow_id=$1`, f.workflow)
	checkCaller(false)
	f.exec(`UPDATE workflow_agent_node_bindings SET workflow_version='release:1' WHERE workflow_id=$1`, f.workflow)
	f.exec(`UPDATE agent_call_contexts SET principal_id=gen_random_uuid() WHERE id=$1`, f.conversation)
	checkCaller(false)
	trace := uuid.New()
	invocation := uuid.NewSHA1(trace, []byte("agent-call:"+f.message))
	f.exec(`INSERT INTO application_trace_runs(id,tenant_id,app_id,source_kind,source_id,provider,config_revision,provider_config,trace_id,root_span_id,session_id,capture_content,capture_agent,state,span_count,payload_bytes,attempts,span_urls,created_at,updated_at)
 VALUES($1,$2,$3,'workflow',$4,'langfuse','revision','{}','01234567890123456789012345678901','0000000000000001','session',false,true,'accepted',1,1,1,'{"0000000000000002":"https://trace.example/span"}',now(),now())`, trace, f.Tenant, f.flow, f.run)
	f.exec(`INSERT INTO application_trace_invocations(id,run_id,agent_id,parent_span_id,span_id,attempt,finalized,created_at,agent_call_id)
 VALUES($1,$2,$3,'0000000000000001','0000000000000002',1,true,now(),$4)`, invocation, trace, f.agent, f.message)
	f.exec(`UPDATE agent_call_parent_runs SET trace_run_id=$2 WHERE id=$1`, f.parent, trace)
	detail := func() object {
		t.Helper()
		return f.JSON("GET", published+"?call_id="+f.message, nil, 200)["detail"].(object)
	}
	d := detail()
	link, ok := d["third_party_trace"].(object)
	if d["target_execution"] == nil || !ok || link["url"] != "https://trace.example/span" || len(link) != 2 {
		t.Fatal(d)
	}
	f.exec(`UPDATE application_trace_invocations SET finalized=false WHERE id=$1`, invocation)
	if d = detail(); d["third_party_trace"] != nil {
		t.Fatal(d)
	}
	f.exec(`UPDATE application_trace_invocations SET finalized=true WHERE id=$1`, invocation)
	f.exec(`UPDATE agent_calls SET execution_ref=gen_random_uuid()::text WHERE id=$1`, f.message)
	if d = detail(); d["target_execution"] != nil || d["third_party_trace"] != nil {
		t.Fatal(d)
	}
}

func TestWorkflowCallPrevious(t *testing.T) {
	f := callRunSetup(t)
	path := f.messageParent()
	earlier, context := uuid.NewString(), uuid.NewString()
	f.exec(`UPDATE agent_calls SET context_id=$1,previous_call_id=$2 WHERE id=$3`, context, earlier, f.call)
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,context_id)
 SELECT $2,tenant_id,parent_run_id,root_run_id,target_kind,target_id,'earlier','request','succeeded','[]',now(),context_id FROM agent_calls WHERE id=$1`, f.call, earlier)
	read := func() object { t.Helper(); return f.JSON("GET", path+"?call_id="+f.call, nil, 200)["detail"].(object) }
	if loc, ok := read()["previous_location"].(object); !ok || loc["message_id"] != f.message || loc["call_id"] != earlier || loc["surface"] != "agent_app" {
		t.Fatal(loc)
	}
	f.exec(`UPDATE agent_calls SET context_id=gen_random_uuid() WHERE id=$1`, earlier)
	if d := read(); d["previous_location"] != nil {
		t.Fatal(d)
	}
}

// spec: agent-v2-workflow-execution/recheck-a-stopped-preview-with-mixed-child-results
func TestWorkflowCallPreviewConfirmation(t *testing.T) {
	f := callRunSetup(t)
	done, pending := uuid.NewString(), uuid.NewString()
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,stop_requested_at,cancel_dispatched_at,terminal_at)
 VALUES($1,$3,$4,$5,'dify',$6,'done','b','succeeded','[]',now(),NULL,NULL,now()),
 ($2,$3,$4,$5,'temporary',$6,'pending','c','running','[]',now(),now(),now(),NULL)`, done, pending, f.Tenant, f.parent, f.run, f.agent)
	f.exec("UPDATE agent_calls SET status='stop_unconfirmed',cancel_dispatched_at=now(),terminal_at=NULL WHERE id=$1", f.call)
	read := func() map[string]object {
		t.Helper()
		rows := f.JSON("GET", f.preview, nil, 200)["items"].([]any)
		if len(rows) != 3 {
			t.Fatal(rows)
		}
		items := make(map[string]object)
		for _, row := range rows {
			item := row.(object)
			if len(item) != 8 {
				t.Fatal(item)
			}
			items[item["call_id"].(string)] = item
		}
		return items
	}
	before := read()
	if before[done]["status"] != "succeeded" || before[f.call]["status"] != "stop_unconfirmed" || before[pending]["status"] != "running" ||
		before[pending]["stop_requested_at"] == nil || before[pending]["stop_confirmed_at"] != nil || before[pending]["terminal_at"] != nil {
		t.Fatal(before)
	}
	f.exec("UPDATE agent_calls SET status='stopped',stop_confirmed_source='native_run_event',stop_confirmed_at=now(),terminal_at=now() WHERE id=$1", pending)
	after := read()
	stopped := after[pending]
	if stopped["status"] != "stopped" || stopped["stop_confirmed_at"] == nil || stopped["stop_confirmed_at"] != stopped["terminal_at"] ||
		!maps.Equal(before[done], after[done]) || !maps.Equal(before[f.call], after[f.call]) {
		t.Fatal(after)
	}
}

// spec: agent-v2-conversation-runtime/recheck-chatflow-attachment-access
// spec: agent-v2-conversation-runtime/reject-unrelated-chatflow-calls
func TestPublishedChatflowCallFiles(t *testing.T) {
	f := callRunSetup(t)
	file := f.delivery()
	f.publish()
	conv, msg := uuid.NewString(), uuid.NewString()
	f.exec("UPDATE apps SET mode='advanced-chat' WHERE id=$1", f.flow)
	f.exec("UPDATE workflows SET type='chat' WHERE id=$1", f.workflow)
	f.exec("UPDATE workflow_runs SET type='chat' WHERE id=$1", f.run)
	f.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,invoke_from,from_account_id)
 VALUES($1,$2,'advanced-chat','Review','{}','normal','console','explore',$3)`, conv, f.flow, f.Account)
	f.exec(`INSERT INTO messages(id,app_id,conversation_id,app_mode,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,invoke_from,from_account_id,workflow_run_id)
 VALUES($1,$2,$3,'advanced-chat','{}','chat','[]',0,'done',0,'USD','console','explore',$4,$5)`, msg, f.flow, conv, f.Account, f.run)
	base := "apps/" + f.flow + "/workflow-app-logs/" + f.run
	calls := base + "/node-executions/" + f.execution + "/agent-calls"
	detail := calls + "?call_id=" + f.call
	download := base + "/agent-calls/" + f.call + "/files/" + file
	check := func(want string) {
		t.Helper()
		files := f.JSON("GET", detail, nil, 200)["detail"].(object)["files"].([]any)
		if len(files) != 1 {
			t.Fatal(files)
		}
		item := files[0].(object)
		url, present := item["download_url"]
		if item["availability"] != want || present != (want == "available") || present && url != "/console/api/"+download {
			t.Fatal(want, item)
		}
	}
	check("available")
	f.download(download)
	f.exec("UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", f.Account, f.Tenant)
	for _, p := range []string{f.nodes, calls, detail, download} {
		f.JSON("GET", p, nil, 403)
	}
	f.exec("UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1 AND tenant_id=$2", f.Account, f.Tenant)
	f.JSON("GET", strings.Replace(detail, f.execution, uuid.NewString(), 1), nil, 404)
	f.JSON("GET", strings.Replace(detail, f.call, uuid.NewString(), 1), nil, 404)
	f.JSON("GET", strings.Replace(download, f.run, uuid.NewString(), 1), nil, 403)

	// Even an existing workflow_app_logs row cannot substitute for the
	// published chatflow turn, its sender or its original definition.
	for _, tc := range []struct{ table, id, set, restore string }{
		{"workflow_runs", f.run, "tenant_id=gen_random_uuid()", "tenant_id='" + f.Tenant + "'"},
		{"workflow_runs", f.run, "triggered_from='debugging'", "triggered_from='app-run'"},
		{"workflow_runs", f.run, "version='draft'", "version='release:1'"},
		{"workflows", f.workflow, "version='draft'", "version='release:1'"},
		{"conversations", conv, "is_deleted=true", "is_deleted=false"},
		{"conversations", conv, "invoke_from='debugger'", "invoke_from='explore'"},
		{"conversations", conv, "invoke_from=NULL", "invoke_from='explore'"},
		{"conversations", conv, "app_id=gen_random_uuid()", "app_id='" + f.flow + "'"},
		{"messages", msg, "app_id=gen_random_uuid()", "app_id='" + f.flow + "'"},
		{"messages", msg, "workflow_run_id=NULL", "workflow_run_id='" + f.run + "'"},
		{"messages", msg, "from_account_id=gen_random_uuid()", "from_account_id='" + f.Account + "'"},
	} {
		t.Log(tc.table, tc.set)
		f.exec("UPDATE "+tc.table+" SET "+tc.set+" WHERE id=$1", tc.id)
		for _, p := range []string{f.nodes, calls, detail} {
			f.JSON("GET", p, nil, 404)
		}
		f.JSON("GET", download, nil, 403)
		f.exec("UPDATE "+tc.table+" SET "+tc.restore+" WHERE id=$1", tc.id)
		check("available")
	}
	f.exec("DELETE FROM workflow_app_logs WHERE workflow_run_id=$1", f.run)
	f.exec("DELETE FROM workflows WHERE id=$1", f.workflow)
	f.download(download)
	f.exec("UPDATE tool_files SET user_id=gen_random_uuid() WHERE id=$1", file)
	check("permission_denied")
	f.JSON("GET", download, nil, 403)
	f.exec("UPDATE tool_files SET user_id=$2 WHERE id=$1", file, f.Account)
	if err := os.Remove(filepath.Join(f.dir, "storage", "tools", file)); err != nil {
		t.Fatal(err)
	}
	check("deleted")
	f.JSON("GET", download, nil, 404)
}
