package acceptance_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestConsoleMessageFeedback(t *testing.T) {
	m := monitorSetup(t)
	user := uuid.NewString()
	m.exec(`UPDATE conversations SET from_source='api',from_account_id=NULL,from_end_user_id=$2 WHERE id=$1`, m.conversation, user)
	m.exec(`UPDATE messages SET from_source='api',from_account_id=NULL,from_end_user_id=$2 WHERE id=$1`, m.message, user)
	m.exec(`INSERT INTO message_feedbacks(app_id,conversation_id,message_id,rating,from_source,from_end_user_id)
 VALUES($1,$2,$3,'like','user',$4)`, m.app, m.conversation, m.message, user)
	agent := "agent/" + m.agent + "/feedbacks"
	app := "apps/" + m.app + "/feedbacks"
	post := func(path string, rating any, want int) {
		t.Helper()
		response := m.JSON("POST", path, object{"message_id": m.message, "rating": rating, "content": "review"}, want)
		if want == 200 && response["result"] != "success" {
			t.Error(response)
		}
	}
	post(app, nil, 400)
	post(agent, "bad", 422)
	post("apps/"+m.flow+"/feedbacks", "like", 404)
	post("agent/"+m.caller+"/feedbacks", "like", 404)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() { post([]string{app, agent}[i%2], "like", 200) })
	}
	wg.Wait()
	post(agent, "dislike", 200)
	check := func(n int) {
		t.Helper()
		var count, actor, userRows int
		err := m.Storage.PG.QueryRow(t.Context(), `SELECT count(*),count(*) FILTER(WHERE from_source='admin' AND from_account_id=$2 AND rating='dislike' AND content='review'),
 count(*) FILTER(WHERE from_source='user' AND from_end_user_id=$3 AND rating='like') FROM message_feedbacks WHERE message_id=$1`, m.message, m.Account, user).Scan(&count, &actor, &userRows)
		if err != nil || count != n+1 || actor != n || userRows != 1 {
			t.Fatal(count, actor, userRows, err)
		}
	}
	check(1)
	post(app, nil, 200)
	check(0)
}

func TestConsoleMessageHistory(t *testing.T) {
	m := monitorSetup(t)
	api := "agent/" + m.agent
	app := "apps/" + m.app
	read := func(base, suffix string, status int) object {
		t.Helper()
		return m.JSON("GET", base+suffix, nil, status)
	}
	history := "/chat-messages?conversation_id=" + m.conversation
	detail := "/messages/" + m.message
	m.exec(`INSERT INTO message_agent_thoughts(message_id,position,thought,tool,created_by_role,created_by)
 VALUES($1,1,'thinking','search','account',$2)`, m.message, m.Account)
	m.exec(`INSERT INTO message_files(message_id,type,transfer_method,url,created_by_role,created_by,belongs_to)
 VALUES($1,'image','remote_url','https://images.example/cover.jpg','account',$2,'user')`, m.message, m.Account)
	m.JSON("POST", api+"/feedbacks", object{"message_id": m.message, "rating": "like"}, 200)
	check := func(d object) {
		t.Helper()
		if d["id"] != m.message || d["query"] != "delegate" || d["from_source"] != "console" || d["total_tokens"] != nil || d["total_price"] != nil || d["currency"] != nil {
			t.Fatal(d)
		}
		feedbacks := d["feedbacks"].([]any)
		if len(feedbacks) != 1 || feedbacks[0].(object)["from_account"].(object)["id"] != m.Account || feedbacks[0].(object)["rating"] != "like" {
			t.Fatal(feedbacks)
		}
		files := d["message_files"].([]any)
		if len(files) != 1 || files[0].(object)["url"] != "https://images.example/cover.jpg" || len(d["agent_thoughts"].([]any)) != 1 {
			t.Fatal(d)
		}
	}
	check(read(api, detail, 200))
	check(read(app, detail, 200))
	page := read(api, history, 200)
	if page["limit"] != float64(20) || page["has_more"] != false {
		t.Fatal(page)
	}
	check(page["data"].([]any)[0].(object))
	before, same := uuid.NewString(), uuid.NewString()
	for _, id := range []string{before, same} {
		m.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,from_account_id)
 SELECT $1,app_id,conversation_id,'{}','older','[]',0,'a',0,'USD','console',created_at-interval '1 minute',from_account_id FROM messages WHERE id=$2`, id, m.message)
	}
	first := read(app, history+"&limit=1&first_id=", 200)
	if first["has_more"] != true || first["data"].([]any)[0].(object)["id"] != m.message {
		t.Fatal(first)
	}
	last := read(api, history+"&limit=1&first_id="+m.message, 200)
	if last["has_more"] != false || len(last["data"].([]any)) != 1 {
		t.Fatal(last)
	}
	if rows := read(app, history+"&first_id="+before, 200)["data"].([]any); len(rows) != 0 {
		t.Fatal(rows)
	}
	read(api, history+"&first_id="+uuid.NewString(), 404)
	read(api, history+"&limit=0", 422)
	read("agent/"+m.caller, detail, 404)
	read("apps/"+m.flow, history, 404)
	m.exec(`UPDATE conversations SET from_account_id=gen_random_uuid() WHERE id=$1`, m.conversation)
	read(api, history, 404)
	read(app, history, 404)
	check(read(api, detail, 200))
	m.exec(`UPDATE apps SET mode='chat' WHERE id=$1`, m.app)
	if page := read(app, history, 200); len(page["data"].([]any)) != 3 {
		t.Fatal(page)
	}
}

func TestConsoleMessageHandoffs(t *testing.T) {
	f := callRunSetup(t)
	f.messageParent()
	path := "agent/" + f.agent + "/chat-messages?conversation_id=" + f.conversation
	f.exec(`UPDATE messages SET message_metadata='{"agent_stop_requested":true}' WHERE id=$1`, f.message)
	f.exec(`UPDATE agent_calls SET log_input='{"task":"do","password":"hidden"}',log_output='{"result":"ok"}' WHERE id=$1`, f.call)
	f.exec(`INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,log_payload,created_at)
 SELECT gen_random_uuid(),$1,$2,n,'progress-'||n,n::text,'key','progress','{"text":"private"}','{"text":"shown"}',now() FROM generate_series(1,101) n`, f.Tenant, f.call)
	read := func() object { t.Helper(); return f.JSON("GET", path, nil, 200)["data"].([]any)[0].(object) }
	row := read()
	if row["error"] != "A stop was requested for this Agent run." {
		t.Fatal(row["error"])
	}
	entries := row["agent_calls"].([]any)
	if len(entries) != 1 {
		t.Fatal(len(entries))
	}
	exchange := entries[0].(object)
	if exchange["call_id"] != f.call || exchange["last_sequence"] != float64(101) || exchange["next_sequence"] != float64(100) || exchange["has_more"] != true {
		t.Fatal("history cursor")
	}
	for _, field := range []string{"files", "usage", "error_message", "previous_location", "target_execution", "third_party_trace", "internal_trace", "input_data"} {
		if _, has := exchange[field]; has {
			t.Fatalf("unexpected field %q", field)
		}
	}
	events := exchange["messages"].([]any)
	if len(events) != 100 || events[99].(object)["payload"].(object)["text"] != "shown" || exchange["input"].(object)["password"] != "[redacted]" {
		t.Fatal("unfiltered exchange")
	}
	if _, ok := f.JSON("GET", "agent/"+f.agent+"/messages/"+f.message, nil, 200)["agent_calls"]; ok {
		t.Fatal("single-message lookup crossed into history")
	}
	f.exec(`UPDATE agent_call_parent_runs SET principal_id=gen_random_uuid() WHERE conversation_id=$1`, f.conversation)
	if _, has := read()["agent_calls"]; has {
		t.Fatal("another actor's handoff")
	}
}

func TestConsoleMessageSuggestions(t *testing.T) {
	m := monitorSetup(t)
	suffix := "/chat-messages/" + m.message + "/suggested-questions"
	path := "agent/" + m.agent + suffix
	// Published Agent disables this feature. Only this account's selected
	// debug conversation can see the enabled personal build settings.
	m.exec(`UPDATE agent_config_snapshots SET config_snapshot='{"app_features":{"suggested_questions_after_answer":{"enabled":false}}}' WHERE agent_id=$1`, m.agent)
	m.JSON("GET", path, nil, 403)
	m.exec(`INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,account_id,draft_owner_key,config_snapshot,created_by,updated_by)
 VALUES(gen_random_uuid(),$1,$2,'debug_build',$3::uuid,$3::uuid::text,'{"app_features":{"suggested_questions_after_answer":{"enabled":true}}}',$3,$3)`, m.Tenant, m.agent, m.Account)
	m.JSON("GET", path, nil, 403)
	m.exec(`UPDATE agent_debug_conversations SET conversation_id=$5
 WHERE tenant_id=$1 AND agent_id=$2 AND app_id=$3 AND account_id=$4 AND draft_type='debug_build'`, m.Tenant, m.agent, m.app, m.Account, m.conversation)
	for _, url := range []string{path, "apps/" + m.app + suffix} {
		if v := m.JSON("GET", url, nil, 200); v["data"] == nil || v["result"] != nil {
			t.Fatal(v)
		}
	}
	m.exec(`UPDATE messages SET from_account_id=gen_random_uuid() WHERE id=$1`, m.message)
	m.JSON("GET", path, nil, 404)
}

func TestConsoleMessageStopScope(t *testing.T) {
	f := callRunSetup(t)
	f.messageParent()
	task := uuid.NewString()
	f.exec(`INSERT INTO agent_call_contexts(id,tenant_id,app_id,parent_agent_id,principal_kind,principal_id,surface,conversation_id,target_kind,target_id,generation)
 VALUES($1,$2,$3,$4,'account',$5,'agent_app',$6,'dify',$4,1)`, f.call, f.Tenant, f.app, f.agent, f.Account, f.conversation)
	f.exec(`UPDATE agent_calls SET stop_requested_at=NULL,terminal_at=NULL,status='running',context_id=id WHERE id=$1`, f.call)
	f.exec(`UPDATE agent_call_parent_runs SET app_task_id=$2,config=jsonb_build_object('configuration_id',gen_random_uuid(),'configured_targets','[]'::jsonb) WHERE conversation_id=$1`, f.conversation, task)
	f.exec(`INSERT INTO go_message_tasks(tenant_id,app_id,message_id,task_id,expires_at) VALUES($1,$2,$3,$4,now()+interval '5 minutes')`, f.Tenant, f.app, f.message, task)
	f.exec(`UPDATE messages SET invoke_from='explore' WHERE id=$1`, f.message)
	suffix := "/chat-messages/" + task + "/stop"
	paths := []string{"apps/" + f.app + suffix, "agent/" + f.agent + suffix}
	check := func(stopped bool) {
		t.Helper()
		var message, parent, child bool
		err := f.Storage.PG.QueryRow(t.Context(), `SELECT t.stopping,p.closed_at IS NOT NULL,coalesce(k.stop_requested_reason='app_stopped',false)
 FROM go_message_tasks t JOIN agent_call_parent_runs p ON p.app_task_id=t.task_id JOIN agent_calls k ON k.parent_run_id=p.id WHERE t.task_id=$1`, task).Scan(&message, &parent, &child)
		if err != nil || message != stopped || parent != stopped || child != stopped {
			t.Fatal(stopped, message, parent, child, err)
		}
	}
	for _, p := range paths {
		f.JSON("POST", p, nil, 200)
		check(false)
	}
	f.exec(`UPDATE messages SET invoke_from='debugger' WHERE id=$1`, f.message)
	f.JSON("POST", "agent/"+f.caller+suffix, nil, 200)
	check(false)
	// The nested cancellation and main stop marker must roll back together.
	f.exec(`ALTER TABLE agent_calls ADD CONSTRAINT reject_stop CHECK(stop_requested_at IS NULL) NOT VALID`)
	f.JSON("POST", paths[1], nil, 500)
	check(false)
	f.exec(`ALTER TABLE agent_calls DROP CONSTRAINT reject_stop`)
	for _, p := range paths {
		f.JSON("POST", p, nil, 200)
		check(true)
	}
}

func TestConsoleMessageLegacyAgentLog(t *testing.T) {
	m := monitorSetup(t)
	root := "apps/" + m.app + "/agent/logs"
	get := func(conv, id string, want int) object {
		t.Helper()
		return m.JSON("GET", root+"?conversation_id="+conv+"&message_id="+id, nil, want)
	}
	get(m.conversation, m.message, 404)
	cfg := uuid.NewString()
	m.exec(`INSERT INTO app_model_configs(id,app_id,agent_mode) VALUES($1,$2,
     '{"enabled":true,"strategy":"function_call","tools":[{"enabled":true,"provider_type":"builtin","provider_id":"time","tool_name":"clock"}]}')`, cfg, m.app)
	m.exec(`UPDATE apps SET mode='agent-chat',app_model_config_id=$2 WHERE id=$1`, m.app, cfg)
	m.exec(`UPDATE accounts SET name='Viewer',timezone='Asia/Shanghai' WHERE id=$1`, m.Account)
	get("bad", m.message, 422)
	get(m.conversation, uuid.NewString(), 400)
	get(uuid.NewString(), m.message, 400)
	m.exec(`INSERT INTO message_agent_thoughts(message_id,position,tokens,thought,tool,tool_input,observation,tool_process_data,tool_labels_str,tool_meta_str,message_files,created_by_role,created_by,created_at)
    VALUES($1,2,5,'repeat','clock;clock','{"clock":{"city":"two"}}','{"clock":"last"}',
        '{"fc_tool_calls_v1":[{"tool_call_id":"a","tool_name":"clock","input":{"city":"one"},"output":"first","meta":{"time_cost":0.5,"credential":"internal"}},
        {"tool_call_id":"b","tool_name":"clock","input":{"city":"two"},"output":null,"meta":{"error":"offline","tool_parameters":{"zone":"UTC"}}}]}',
        '{"clock":{"zh_Hans":"时钟"}}','{}','["file-id"]','account',$2,'2026-01-01 08:00:00.1234'),
    ($1,1,3,'old','clock','{"city":"old"}','plain text','bad','{}','{"clock":{"tool_config":{"tool_provider_type":"dataset-retrieval","tool_provider":"hidden"}}}','[]','account',$2,'2026-01-01 08:00')`, m.message, m.Account)
	m.exec(`INSERT INTO message_files(message_id,type,transfer_method,url,created_by_role,created_by,belongs_to)
        VALUES($1,'image','remote_url','https://images.example/a.jpg','account',$2,'user')`, m.message, m.Account)
	result := get(m.conversation, m.message, 200)
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "internal") || strings.Contains(string(raw), "hidden") {
		t.Fatal("private metadata returned")
	}
	meta := result["meta"].(object)
	if meta["executor"] != "Viewer" || meta["total_tokens"] != float64(8) || meta["agent_mode"] != "function_call" || meta["start_time"] != "2026-01-01T16:00:00+08:00" || meta["elapsed_time"] != float64(2) || meta["iterations"] != float64(2) {
		t.Fatal(meta)
	}
	items := result["iterations"].([]any)
	first := items[0].(object)["tool_calls"].([]any)[0].(object)
	if first["tool_icon"] != "" || first["tool_input"].(object)["city"] != "old" || first["tool_output"] != "plain text" || first["tool_label"] != "clock" {
		t.Fatal(first)
	}
	second := items[1].(object)
	calls := second["tool_calls"].([]any)
	a, b := calls[0].(object), calls[1].(object)
	if second["created_at"] != "2026-01-01T08:00:00.123400" || second["files"].([]any)[0] != "file-id" || second["tokens"] != float64(5) ||
		a["tool_label"].(object)["zh_Hans"] != "时钟" || !strings.HasSuffix(a["tool_icon"].(string), "/builtin/time/icon") || a["time_cost"] != 0.5 ||
		a["tool_input"].(object)["city"] != "one" || a["tool_output"] != "first" || b["status"] != "error" || b["error"] != "offline" || len(b["tool_output"].(object)) != 0 || b["tool_parameters"].(object)["zone"] != "UTC" {
		t.Fatal(second)
	}
	if file := result["files"].([]any)[0].(object); file["url"] != "https://images.example/a.jpg" || file["extension"] != ".jpg" || file["belongs_to"] != "user" {
		t.Fatal(file)
	}
	m.exec(`UPDATE messages SET app_id=$2 WHERE id=$1`, m.message, m.flow)
	get(m.conversation, m.message, 400)
}

func TestConsoleMessageDelete(t *testing.T) {
	m := monitorSetup(t)
	root := "apps/" + m.app + "/chat-conversations/"
	path := root + m.conversation
	m.JSON("DELETE", "apps/"+m.flow+"/chat-conversations/"+m.conversation, nil, 404)
	m.JSON("DELETE", root+uuid.NewString(), nil, 404)
	m.exec(`UPDATE conversations SET from_account_id=gen_random_uuid() WHERE id=$1`, m.conversation)
	m.JSON("DELETE", path, nil, 404)
	m.exec(`UPDATE conversations SET from_account_id=NULL,from_source='api',from_end_user_id=gen_random_uuid() WHERE id=$1`, m.conversation)
	m.JSON("DELETE", path, nil, 404)
	m.exec(`UPDATE conversations SET from_account_id=$2,from_source='console',from_end_user_id=NULL,agent_workspace_binding_id=gen_random_uuid() WHERE id=$1`, m.conversation, m.Account)
	m.JSON("DELETE", path, nil, 409)
	m.exec(`UPDATE conversations SET agent_workspace_binding_id=NULL WHERE id=$1`, m.conversation)
	m.exec(`UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2`, m.Tenant, m.Account)
	m.JSON("DELETE", path, nil, 403)
	m.exec(`UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1 AND account_id=$2`, m.Tenant, m.Account)
	m.JSON("DELETE", path, nil, 204)
	if m.JSON("DELETE", path, nil, 404)["code"] != "conversation_not_found" {
		t.Fatal("missing deletion contract")
	}
}

func TestConsoleMessageVariables(t *testing.T) {
	m := monitorSetup(t)
	root := "apps/" + m.app + "/conversation-variables"
	m.JSON("GET", root, nil, 404)
	m.exec(`UPDATE apps SET mode='advanced-chat' WHERE id=$1`, m.app)
	m.JSON("GET", root, nil, 422)
	m.JSON("GET", root+"?conversation_id=bad", nil, 422)
	key := uuid.NewString()
	m.exec(`INSERT INTO workflow_conversation_variables(id,app_id,conversation_id,data,created_at,updated_at) VALUES
    ($1,$2,$3,'{"id":"original","name":"calls","value_type":"integer","value":8,"description":"Count"}','2026-01-01','2026-01-02'),
    (gen_random_uuid(),$2,$3,'{"name":"data","value_type":"object","value":{"a":true,"b":null}}','2026-01-02','2026-01-03'),
    (gen_random_uuid(),$4,$3,'{"name":"hidden","value_type":"string","value":"other"}','2025-01-01','2025-01-01')`, key, m.app, m.conversation, m.flow)
	path := root + "?conversation_id="
	get := func(id string) object { return m.JSON("GET", path+id, nil, 200) }
	if page := get(uuid.NewString()); len(page["data"].([]any)) != 0 {
		t.Fatal(page)
	}
	page := get(m.conversation)
	if page["page"] != float64(1) || page["limit"] != float64(100) || page["total"] != float64(2) || page["has_more"] != false {
		t.Fatal(page)
	}
	items := page["data"].([]any)
	a, b := items[0].(object), items[1].(object)
	if a["value_type"] != "number" || a["value"] != "8" || a["id"] != key || a["description"] != "Count" || a["created_at"] != float64(1767225600) || b["value"] != "{'a': True, 'b': None}" {
		t.Fatal(items)
	}
	m.exec(`INSERT INTO workflow_conversation_variables(id,app_id,conversation_id,data,created_at)
        SELECT gen_random_uuid(),$1,$2,'{"name":"tail","value_type":"string","value":"x"}','2026-03-01' FROM generate_series(1,101)`, m.app, m.conversation)
	page = get(m.conversation)
	if page["total"] != float64(100) || len(page["data"].([]any)) != 100 || page["has_more"] != false {
		t.Fatal(page["total"])
	}
}
