package acceptance_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type monitorFixture struct {
	*deployment
	stopAPI                                                           func()
	agent, app, caller, flow, workflow, conversation, message, source string
}

func monitorSetup(t *testing.T, env ...string) monitorFixture {
	t.Helper()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const secret = "test-log-sources"
	d.env = append(d.env, "SECRET_KEY="+secret)
	d.env = append(d.env, env...)
	stopAPI := d.start("api")
	d.Login()
	target := d.JSON("POST", "agent", object{"name": "Writer"}, 201)
	parent := d.JSON("POST", "agent", object{"name": "Assistant"}, 201)
	m := monitorFixture{deployment: d, stopAPI: stopAPI, agent: target["id"].(string), app: target["app_id"].(string), caller: parent["id"].(string), workflow: uuid.NewString(), conversation: uuid.NewString(), message: uuid.NewString()}
	m.flow = d.JSON("POST", "apps", object{"name": "Flow", "mode": "workflow"}, 201)["id"].(string)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("agent-log-caller:" + d.Tenant + ":" + m.agent + ":" + m.caller))
	m.source = "caller:" + hex.EncodeToString(mac.Sum(nil))
	m.exec(`UPDATE accounts SET timezone='UTC' WHERE id=$1`, d.Account)
	m.exec(`UPDATE agents SET icon_type='image',icon=gen_random_uuid()::text WHERE id=$1`, m.caller)
	m.exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'node','roster_agent',$4,'{}','release:1'),($1,$2,$3,'other','roster_agent',$4,'{}','release:1')`, d.Tenant, m.flow, m.workflow, m.agent)
	m.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,created_at,from_account_id)
 VALUES($1,$2,'agent','Delegated','{}','normal','console','2026-01-01 08:00',$3)`, m.conversation, m.app, d.Account)
	m.exec(`INSERT INTO agent_call_contexts(id,tenant_id,app_id,parent_agent_id,principal_kind,principal_id,surface,target_kind,target_id,generation)
 VALUES($1,$2,$3,$4,'account',$5,'agent','dify',$6,1)`, m.conversation, d.Tenant, parent["app_id"], m.caller, d.Account, m.agent)
	m.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,context_id)
 VALUES($1,$2,gen_random_uuid(),gen_random_uuid(),'dify',$3,'digest','request','succeeded','[]','2026-01-01 08:00',$4)`, m.message, d.Tenant, m.agent, m.conversation)
	m.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,from_account_id,message_tokens,answer_tokens,provider_response_latency,total_price)
 VALUES($1,$2,$3,'{}','delegate','[]',0,'done',0,'USD','console','2026-01-01 08:00',$4,3,5,2,0.125)`, m.message, m.app, m.conversation, d.Account)
	return m
}

func (m monitorFixture) exec(q string, args ...any) {
	m.T.Helper()
	pgtest.Exec(m.T, m.Storage.PG, q, args...)
}

func (m monitorFixture) get(path string) object {
	m.T.Helper()
	return m.JSON("GET", "agent/"+m.agent+"/"+path, nil, 200)
}

func TestAgentMonitorSources(t *testing.T) {
	m := monitorSetup(t)
	read := func() object { t.Helper(); return m.get("log-sources") }
	result := read()
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), m.caller) || strings.Contains(string(raw), m.workflow) {
		t.Fatal("caller or workflow version leaked", string(raw))
	}
	groups := result["groups"].([]any)
	data := result["data"].([]any)
	if len(groups) != 2 || len(data) != 3 || len(groups[0].(object)["sources"].([]any)) != 2 || len(groups[1].(object)["sources"].([]any)) != 1 {
		t.Fatal(result)
	}
	if data[0].(object)["id"] != "direct:"+m.app || data[2].(object)["id"] != "workflow:"+m.flow {
		t.Fatal(result)
	}
	caller := data[1].(object)
	if caller["app_id"] != m.app || caller["id"] != m.source || caller["app_name"] != "Assistant" || caller["app_icon"] != nil {
		t.Fatal(caller, m.source)
	}
	m.exec(`UPDATE conversations SET is_deleted=true WHERE id=$1`, m.conversation)
	if got := read()["data"].([]any); len(got) != 2 {
		t.Fatal(got)
	}
	m.exec(`UPDATE conversations SET is_deleted=false WHERE id=$1`, m.conversation)
	m.exec(`UPDATE agents SET status='archived' WHERE id=$1`, m.caller)
	if got := read()["data"].([]any); len(got) != 2 {
		t.Fatal(got)
	}
	m.JSON("GET", "agent/"+uuid.NewString()+"/log-sources", nil, 404)
}

func (m monitorFixture) addMonitorHistory() (string, string) {
	direct, chatID, endUser := uuid.NewString(), uuid.NewString(), uuid.NewString()
	parent := m.JSON("POST", "apps", object{"mode": "advanced-chat", "name": "Outer"}, 201)["id"].(string)
	m.exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,created_at,from_end_user_id)
 VALUES($1,$2,'agent','Direct','{}','normal','api','2026-01-01 09:00',$3),
 ($4,$5,'advanced-chat','Nested','{}','normal','api','2026-01-03 12:00',$3)`, direct, m.app, endUser, chatID, parent)
	run, nested := uuid.NewString(), uuid.NewString()
	m.exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,total_tokens,created_at)
 VALUES($1,$2,$3,$4,'workflow','app-run','release:1','succeeded','end_user',$5,200,'2026-01-02 10:00'),
 ($6,$2,$7,gen_random_uuid(),'chat','app-run','outer','succeeded','end_user',$5,300,'2026-01-03 12:00')`, run, m.Tenant, m.flow, m.workflow, endUser, nested, parent)
	m.exec(`INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,from_end_user_id,message_tokens,answer_tokens,provider_response_latency,total_price,invoke_from,workflow_run_id)
 SELECT a,conv,'{}',query,'[]',0,'ok',0,'USD','api',stamp::timestamp,$3,2,2,1,0.25,origin,run FROM (VALUES
 ($1::uuid,$2::uuid,'browser','2026-01-01 09:01','web-app',NULL::uuid),
 ($1,$2,'debug','2026-01-01 09:02','debugger',null),
 ($4::uuid,$5::uuid,'nested','2026-01-03 12:00','service-api',$6::uuid),
 (gen_random_uuid(),$5,'wrong app','2026-01-03 12:00','service-api',$6)) x(a,conv,query,stamp,origin,run)`, m.app, direct, endUser, parent, chatID, nested)
	m.exec(`INSERT INTO message_feedbacks(app_id,conversation_id,message_id,from_source,rating) VALUES ($1,$2,$3,'user','like')`, m.app, m.conversation, m.message)
	m.exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,outputs,process_data,execution_metadata,elapsed_time,created_at,finished_at,created_by_role,created_by)
 SELECT gen_random_uuid(),$1,$2,$3,run,origin,idx,node,'agent','Writer','succeeded','{"text":"ok"}',process,meta,2,stamp::timestamp,stamp::timestamp+interval '2 seconds','end_user',$4 FROM (VALUES
 ($5::uuid,'workflow-run',1,'node','{}','{"total_tokens":10,"total_price":0.25,"agent_log":{"agent_backend":{"usage":{"total_tokens":99,"completion_tokens":4}}}}','2026-01-02 11:00'),
 ($5,'workflow-run',2,'other',null,'{"agent_log":{"agent_backend":{"usage":{"total_tokens":11,"total_price":"0.5","completion_tokens":5}}}}','2026-01-02 11:02'),
 ($5,'workflow-run',3,'node','{"workflow_agent_binding_id":"stale"}','{"total_tokens":99}','2026-01-02 11:03'),
 ($6::uuid,'workflow-tool',4,'node','{}','{"total_tokens":100}','2026-01-03 12:00'),
 ($6,'workflow-tool',5,'other','{}','{"total_tokens":100}','2026-01-03 12:00')
 ) x(run,origin,idx,node,process,meta,stamp)`, m.Tenant, m.flow, m.workflow, endUser, run, nested)
	return direct, run
}

func TestAgentMonitorStatistics(t *testing.T) {
	m := monitorSetup(t)
	m.addMonitorHistory()
	report := func(query string) object { t.Helper(); return m.get("statistics/summary?" + query) }
	v := report("")
	totals := v["summary"].(object)
	charts := v["charts"].(object)
	if v["source"] != "all" || len(charts) != 8 || totals["total_messages"] != 5.0 || totals["total_conversations"] != 4.0 || totals["total_tokens"] != 41.0 || totals["total_end_users"] != 3.0 || totals["total_price"] != "1.625000000000000000000000000" || totals["user_satisfaction_rate"] != 20.0 || totals["average_response_time"] != 1800.0 || totals["tokens_per_second"] != 2.2222 {
		t.Fatal(v)
	}
	for _, series := range charts {
		rows := series.([]any)
		if len(rows) != 3 || rows[0].(object)["date"] != "2026-01-01" || rows[2].(object)["date"] != "2026-01-03" {
			t.Fatal(rows)
		}
	}
	if rate := charts["user_satisfaction_rate"].([]any)[0].(object)["rate"]; rate != 33.33 {
		t.Fatal(rate)
	}
	source := "workflow:" + m.flow + ":" + m.workflow + ":release:1:"
	for query, tokens := range map[string]float64{
		"source=webapp": 16, "source=web": 4, "source=dev": 4, "source=api": 0, "source=workflow": 25,
		"source=workflow:" + m.flow: 25, "source=workflow:" + uuid.NewString(): 0,
		"source=" + source + "node": 14, "source=" + source + "other": 15,
		"source=" + m.source: 8, "source=caller:wrong": 0, "source=direct:" + m.app: 4, "source=direct:" + m.flow: 0,
		"start=2026-01-02+10:00&end=2026-01-03+12:00": 21,
	} {
		v := report(query)
		if v["summary"].(object)["total_tokens"] != tokens {
			t.Fatal(query, tokens, v)
		}
		if tokens == 0 && (v["summary"].(object)["total_price"] != "0" || len(v["charts"].(object)["daily_messages"].([]any)) != 0) {
			t.Fatal(query, v)
		}
	}
	// Old tool executions have no pin. Once two binding versions exist,
	// neither can claim the Chatflow usage without the recorded binding ID.
	m.exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version)
 SELECT tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,'release:2'
 FROM workflow_agent_node_bindings WHERE workflow_id=$1`, m.workflow)
	if v := report("source=workflow")["summary"].(object); v["total_tokens"] != 21.0 {
		t.Fatal(v)
	}
	m.exec(`UPDATE workflow_node_executions n SET process_data=json_build_object('workflow_agent_binding_id',b.id)::text
 FROM workflow_agent_node_bindings b WHERE n.workflow_id=$1 AND n.node_id='node' AND n.triggered_from='workflow-tool'
 AND b.workflow_id=n.workflow_id AND b.node_id=n.node_id AND b.workflow_version='release:2'`, m.workflow)
	if v := report("source=workflow:" + m.flow + ":" + m.workflow + ":release:2:node")["summary"].(object); v["total_tokens"] != 4.0 {
		t.Fatal(v)
	}
	if v := report("source=" + source + "node")["summary"].(object); v["total_tokens"] != 10.0 {
		t.Fatal(v)
	}
	for _, query := range []string{"source=unknown", "source=workflow:prefix:broken", "start=no"} {
		if v := m.JSON("GET", "agent/"+m.agent+"/statistics/summary?"+query, nil, 400); v["code"] != "bad_request" {
			t.Fatal(query, v)
		}
	}
}

func TestLogIdentityOptions(t *testing.T) {
	m := monitorSetup(t)
	direct, run := m.addMonitorHistory()
	m.exec(`UPDATE accounts SET name='Audit Reader' WHERE id=$1`, m.Account)
	m.exec(`INSERT INTO end_users(id,tenant_id,app_id,type,session_id)
 SELECT from_end_user_id,$1,app_id,'web_app','Audit_100%' FROM conversations WHERE id=$2`, m.Tenant, direct)
	m.exec(`INSERT INTO end_users(tenant_id,app_id,type,session_id) VALUES($1,$2,'web_app','Audit Private')`, m.Tenant, m.app)
	m.exec(`INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT tenant_id,app_id,workflow_id,id,'service-api','end_user',created_by FROM workflow_runs WHERE id=$1`, run)
	agent := "agent/" + m.agent + "/logs/identity-options"
	web := "apps/" + m.app + "/chat-conversations/identity-options"
	flow := "apps/" + m.flow + "/workflow-app-logs/identity-options"
	check := func(path, key string, labels ...string) {
		t.Helper()
		rows := m.JSON("GET", path+"?keyword="+key, nil, 200)["data"].([]any)
		if len(rows) != len(labels) {
			t.Fatal(path, key, rows)
		}
		for i, row := range rows {
			if row.(object)["label"] != labels[i] {
				t.Fatal(path, rows)
			}
		}
	}
	check(web, "+AuDiT+", "Audit_100%", "Audit Reader")
	check(web, "audit_", "Audit_100%")
	check(web, "100%25", "Audit_100%")
	check(web, m.Account, "Audit Reader")
	check(flow, "audit", "Audit_100%")
	check(agent, "audit", "Audit_100%")
	m.exec(`UPDATE messages SET invoke_from='explore' WHERE id=$1`, m.message)
	check(agent, "audit", "Audit_100%", "Audit Reader")
	m.exec(`UPDATE conversations SET is_deleted=true WHERE id=$1`, direct)
	check(web, "audit", "Audit Reader")
	m.exec(`UPDATE workflow_app_logs SET app_id=$1 WHERE workflow_run_id=$2`, m.app, run)
	check(flow, "audit")
	for _, path := range []string{web, flow, agent} {
		for _, query := range []string{"", "?keyword=+++", "?keyword=" + strings.Repeat("a", 256)} {
			if got := m.JSON("GET", path+query, nil, 422); got["code"] != "unprocessable_entity" {
				t.Fatal(got)
			}
		}
	}
	m.JSON("GET", "apps/"+m.app+"/workflow-app-logs/identity-options", nil, 404)
	m.JSON("GET", "apps/"+m.flow+"/chat-conversations/identity-options", nil, 422)
}

func TestAgentMonitorLogs(t *testing.T) {
	m := monitorSetup(t)
	direct, _ := m.addMonitorHistory()
	m.exec(`UPDATE messages SET updated_at=created_at WHERE app_id=$1`, m.app)
	m.exec(`UPDATE conversations SET name='Agent Call context' WHERE id=$1`, m.conversation)
	m.exec(`UPDATE agent_calls SET log_input='{"task":"check token=private\nsecond"}' WHERE id=$1`, m.message)
	m.exec(`INSERT INTO message_feedbacks(app_id,conversation_id,message_id,from_source,rating) VALUES ($1,$2,$3,'admin','dislike')`, m.app, m.conversation, m.message)
	m.exec(`INSERT INTO end_users(tenant_id,app_id,id,type,session_id) SELECT $1,app_id,from_end_user_id,'web_app','session-a' FROM conversations WHERE id=$2`, m.Tenant, direct)
	list := func(query string, total float64) []any {
		t.Helper()
		page := m.get("logs?" + query)
		if page["total"] != total {
			t.Fatalf("%s total want %v got %v", query, total, page)
		}
		return page["data"].([]any)
	}
	rows := list("sort_by=created_at&sort_order=asc", 6)
	first := rows[0].(object)
	if first["id"] != m.conversation || first["is_sub_agent"] != true || first["caller_agent_name"] != "Assistant" || first["title"] != "check token=[redacted]" || first["user_rate"] != 1.0 || first["operation_rate"] != 0.0 || first["unread"] != true {
		t.Fatal(first)
	}
	web := rows[1].(object)
	if web["id"] != direct || web["end_user_session_id"] != "session-a" || web["message_count"] != 1.0 || web["is_sub_agent"] != false {
		t.Fatal(web)
	}
	if rows[2].(object)["source"].(object)["id"] != "workflow:"+m.flow+":"+m.workflow+":release:1:node" {
		t.Fatal(rows[2])
	}
	list("source=webapp", 2)
	list("source=direct:"+m.app, 1)
	list("source="+m.source, 1)
	list("source=caller:"+m.caller, 0)
	list("source=workflow:"+m.flow+":"+m.workflow+":release:1:node", 2)
	list("source=debugger", 1)
	list("sources%5B1%5D=dev&sources%5B0%5D=api&status=normal", 1)
	list("sources=web&source=workflow", 5)
	list("source=webapp:"+uuid.NewString(), 0)
	list("keyword=Flow", 4)
	list("keyword=%25", 0)
	list("keyword=DEBUG", 0)
	list("status=error", 0)
	list("start=2026-01-02+00:00&end=2026-01-03+00:00", 2)
	list("account_ids="+m.Account, 1)
	list("end_user_ids%5B1%5D="+web["end_user_id"].(string), 5)
	if page := m.get("logs?page=2&limit=1&sort_order=asc"); page["has_more"] != true || page["data"].([]any)[0].(object)["id"] != direct {
		t.Fatal(page)
	}
	if items := list("page=20&limit=1", 6); len(items) != 0 {
		t.Fatal(items)
	}
	m.exec(`UPDATE messages SET status='paused' WHERE conversation_id=$1 AND invoke_from='web-app'`, direct)
	m.exec(`UPDATE workflow_node_executions SET status='exception' WHERE node_id='other' AND workflow_id=$1`, m.workflow)
	list("statuses=paused&statuses=failed", 3)
	list("status=success", 3)
	m.exec(`UPDATE agents SET status='archived' WHERE id=$1`, m.caller)
	hidden := list("account_ids="+m.Account, 1)[0].(object)
	if hidden["caller_agent_name"] != nil || hidden["source"].(object)["app_name"] != "—" {
		t.Fatal(hidden)
	}
	list("source="+m.source, 0)
	for _, q := range []string{"page=0", "sort_order=first", "end_user_ids=bad", "limit=101"} {
		m.JSON("GET", "agent/"+m.agent+"/logs?"+q, nil, 422)
	}
	for _, q := range []string{"source=other", "status=archived", "start=1"} {
		m.JSON("GET", "agent/"+m.agent+"/logs?"+q, nil, 400)
	}
}

// spec: agent-v2-conversation-runtime/explain-stopped-executions-in-history
func TestAgentMonitorMessages(t *testing.T) {
	m := monitorSetup(t)
	direct, run := m.addMonitorHistory()
	m.exec(`UPDATE messages SET updated_at=created_at WHERE app_id=$1`, m.app)
	m.exec(`UPDATE conversations SET updated_at='2026-01-01 09:02:00' WHERE id=$1`, direct)
	m.exec(`INSERT INTO message_agent_thoughts(message_id,position,thought,tool_labels_str,tool_meta_str,created_by_role,created_by)
 VALUES($1,2,'second','{}','{}','account',$2),
 ($1,1,'first','{"search":"search"}','{"private":"hidden","agent_v2_tool_activity":{"id":"run:call","run_id":"run","tool_call_id":"call","tool_name":"search","status":"succeeded"}}','account',$2)`, m.message, m.Account)
	messages := func(id, query string, total float64) []any {
		t.Helper()
		page := m.get("logs/" + id + "/messages?" + query)
		if page["total"] != total {
			t.Fatal(id, query, total, page)
		}
		return page["data"].([]any)
	}
	read := func(id string) string {
		t.Helper()
		var stamp string
		if err := m.Storage.PG.QueryRow(t.Context(), `SELECT coalesce(read_account_id::text||'/'||read_at::text,'') FROM conversations WHERE id=$1`, id).Scan(&stamp); err != nil {
			t.Fatal(err)
		}
		return stamp
	}
	messages(direct, "source=web&keyword=missing", 0)
	messages(direct, "source=workflow", 0)
	messages(direct, "source=direct:"+m.app+"&page=3", 1)
	if rows := messages(direct, "source=dev", 1); rows[0].(object)["query"] != "debug" || read(direct) != "" {
		t.Fatal(rows)
	}
	m.exec(`UPDATE messages SET answer='partial',message_metadata='{"agent_stop_requested":true}' WHERE conversation_id=$1 AND invoke_from='web-app'`, direct)
	pending := messages(direct, "source=web", 1)[0].(object)
	if pending["answer"] != "partial" || pending["status"] == "stopped" || pending["error"] != "A stop was requested for this Agent run." {
		t.Fatal(pending)
	}
	m.exec(`UPDATE messages SET message_metadata='{"agent_stop_requested":true,"agent_stop_confirmed":true}' WHERE conversation_id=$1 AND invoke_from='web-app'`, direct)
	row := messages(direct, "sources=web&sources=dev&limit=1&sort_order=asc", 2)[0].(object)
	first := read(direct)
	if !strings.HasPrefix(first, m.Account+"/") || row["status"] != "stopped" || row["error"] != "The Agent execution was stopped." || row["feedback_enabled"] != true || row["answer"] != "partial" || row["query"] != "browser" {
		t.Fatal(row, first)
	}
	messages(direct, "", 1)
	if read(direct) != first {
		t.Fatal("first read overwritten")
	}
	var stable bool
	if err := m.Storage.PG.QueryRow(t.Context(), `SELECT updated_at='2026-01-01 09:02:00' FROM conversations WHERE id=$1`, direct).Scan(&stable); err != nil || !stable {
		t.Fatal(stable, err)
	}
	messages(m.conversation, "source=direct:"+m.app, 0)
	row = messages(m.conversation, "source="+m.source, 1)[0].(object)
	thoughts := row["agent_thoughts"].([]any)
	if row["id"] != m.message || row["message_id"] != m.message || row["total_tokens"] != 8.0 || row["total_price"] != "0.1250000" || row["feedbacks"].([]any)[0].(object)["rating"] != "like" || read(m.conversation) == "" {
		t.Fatal(row)
	}
	if len(thoughts) != 2 || thoughts[0].(object)["thought"] != "first" || thoughts[0].(object)["tool_activity"].(object)["status"] != "succeeded" {
		t.Fatal(thoughts)
	}
	if raw, _ := json.Marshal(thoughts); strings.Contains(string(raw), "hidden") {
		t.Fatal(string(raw))
	}
	var execution string
	if err := m.Storage.PG.QueryRow(t.Context(), `UPDATE workflow_node_executions SET inputs=$1,outputs='{"answer":"reply"}',execution_metadata=$2
 WHERE workflow_run_id=$3 AND node_id='other' RETURNING id::text`,
		`{"agent_backend_request":{"composition":{"layers":[{"name":"user_prompt","config":{"text":"last"}},{"name":"workflow_node_job_prompt","config":{"user":"first"}}]}}}`,
		`{"total_tokens":125,"agent_log":{"agent_backend":{"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7,"currency":"USD","total_price":"0.05","latency":1.75}}}}`, run).Scan(&execution); err != nil {
		t.Fatal(err)
	}
	detail := messages(execution, "source=workflow", 1)[0].(object)
	if detail["id"] != execution || detail["conversation_id"] != execution || detail["feedback_enabled"] != false || detail["query"] != "first\n\nlast" || detail["answer"] != "reply" || detail["total_tokens"] != 7.0 || detail["total_price"] != "0.05" || detail["latency"] != 1.75 {
		t.Fatal(detail)
	}
	messages(execution, "source=workflow:"+m.flow+":"+m.workflow+":release:1:node", 0)
	messages(execution, "source=webapp", 0)
	messages(uuid.NewString(), "", 0)
}

func TestLogExportAgentPreview(t *testing.T) {
	m := monitorSetup(t)
	m.addMonitorHistory()
	preview := func(q string, logs, rows float64) {
		t.Helper()
		counts := m.get("log-exports/preview?" + q)["counts"].(object)
		if counts["log_count"] != logs || counts["row_count"] != rows {
			t.Fatal(q, counts)
		}
	}
	preview("", 6, 6)
	preview("sources="+m.source, 1, 1)
	preview("sources=caller:absent", 0, 0)
	preview("sources=workflow:"+m.flow+":"+m.workflow+":release:1:node", 2, 2)
	preview("sources=webapp&sources=web&sources=workflow&sources=workflow:"+m.flow, 6, 6)
	preview("sources[0]=web&sources[1]=debugger", 1, 2)
	preview("sources=direct:"+m.app, 1, 1)
	preview("sources=workflow&account_ids="+m.Account, 0, 0)
	preview("account_ids="+m.Account, 1, 1)
	preview("start=2026-01-01+08:00&end=2026-01-01+09:01", 1, 1)
	m.JSON("GET", "agent/"+m.agent+"/log-exports/preview?sources=workflow:broken", nil, 400)
	m.JSON("GET", "agent/"+m.agent+"/log-exports/preview?account_ids=no", nil, 400)
}

// spec: agent-v2-conversation-runtime/filter-delegated-logs-by-visible-caller
// spec: agent-v2-conversation-runtime/keep-the-original-task-title-across-follow-ups
// spec: agent-v2-conversation-runtime/read-a-continued-delegation
func TestDelegatedAgentLogFollowup(t *testing.T) {
	m := monitorSetup(t)
	title := strings.Repeat("交付日期 📦", 60)
	input, err := json.Marshal(object{"task": title + "\r\nprivate second line", "hidden": "private context"})
	if err != nil {
		t.Fatal(err)
	}
	m.exec("UPDATE conversations SET name=$2 WHERE id=$1", m.conversation, string([]rune(title)[:255]))
	m.exec("UPDATE agent_calls SET log_input=$2 WHERE id=$1", m.message, string(input))
	follow := uuid.NewString()
	m.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,context_id,previous_call_id,log_input)
 SELECT $2,tenant_id,parent_run_id,root_run_id,target_kind,target_id,'continue','next','succeeded','[]',created_at+interval '1 minute',context_id,id,'{"task":"changed title"}' FROM agent_calls WHERE id=$1`, m.message, follow)
	m.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,from_account_id)
 VALUES($1,$2,$3,'{}','followup','[]',0,'second',0,'USD','console','2026-01-01 08:01',$4)`, follow, m.app, m.conversation, m.Account)
	detail := "logs/" + m.conversation + "/messages?"
	page := func(path string, total float64) []any {
		t.Helper()
		p := m.get(path)
		raw, _ := json.Marshal(p)
		if p["total"] != total || strings.Contains(string(raw), "private") || strings.Contains(string(raw), m.caller) {
			t.Fatal(path, p)
		}
		return p["data"].([]any)
	}
	for _, filter := range []string{"", "source=" + m.source, "source=webapp:" + m.app, "keyword=followup"} {
		row := page("logs?"+filter, 1)[0].(object)
		if row["id"] != m.conversation || row["title"] != title || row["caller_agent_name"] != "Assistant" || row["is_sub_agent"] != true {
			t.Error(filter, row)
		}
		if filter == "keyword=followup" {
			continue
		}
		source := row["source"].(object)
		if source["id"] != "webapp:"+m.app || source["app_id"] != m.app || row["message_count"] != 2.0 {
			t.Fatal(row)
		}
		messages := page(detail+filter+"&sort_by=created_at&sort_order=asc", 2)
		if len(messages) != 2 || messages[0].(object)["id"] != m.message || messages[1].(object)["id"] != follow {
			t.Fatal(messages)
		}
	}
	if rows := page(detail+"source="+m.source+"&limit=1&page=2&sort_by=created_at&sort_order=asc", 2); len(rows) != 1 || rows[0].(object)["id"] != follow {
		t.Fatal(rows)
	}
	page("logs?source=direct:"+m.app, 0)
	page(detail+"source=direct:"+m.app, 0)
	page(detail+"source=debugger", 0)
	m.exec("UPDATE agents SET status='archived' WHERE id=$1", m.caller)
	page("logs?source="+m.source, 0)
	page(detail+"source="+m.source, 0)
	hidden := page("logs?", 1)[0].(object)
	if hidden["caller_agent_name"] != nil || hidden["source"].(object)["app_name"] != "—" {
		t.Fatal(hidden)
	}
	page(detail, 2)
}

// spec: agent-v2-conversation-runtime/reject-an-unrelated-delegation
func TestAgentLogRequiresSameDelegation(t *testing.T) {
	m := monitorSetup(t)
	check := func(want float64) {
		t.Helper()
		for _, path := range []string{"logs", "logs/" + m.conversation + "/messages"} {
			if page := m.get(path); page["total"] != want || len(page["data"].([]any)) != int(want) {
				t.Fatal(path, page)
			}
		}
	}
	check(1)
	for _, tc := range []struct{ table, id, change, restore string }{
		{"agent_calls", m.message, "target_id=gen_random_uuid()", "target_id='" + m.agent + "'"},
		{"agent_calls", m.message, "tenant_id=gen_random_uuid()", "tenant_id='" + m.Tenant + "'"},
		{"agent_calls", m.message, "target_kind='temporary'", "target_kind='dify'"},
		{"agent_calls", m.message, "context_id=gen_random_uuid()", "context_id='" + m.conversation + "'"},
		{"messages", m.message, "app_id=gen_random_uuid()", "app_id='" + m.app + "'"},
		{"messages", m.message, "invoke_from='debugger'", "invoke_from=NULL"},
		{"conversations", m.conversation, "is_deleted=true", "is_deleted=false"},
	} {
		t.Log(tc.change)
		m.exec("UPDATE "+tc.table+" SET "+tc.change+" WHERE id=$1", tc.id)
		check(0)
		m.exec("UPDATE "+tc.table+" SET "+tc.restore+" WHERE id=$1", tc.id)
		check(1)
	}
	m.exec("DELETE FROM agent_calls WHERE id=$1", m.message)
	check(0)
}
