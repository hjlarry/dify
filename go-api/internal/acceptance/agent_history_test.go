package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// spec: agent-v2-conversation-runtime/restore-direct-calls-for-an-owned-message
func TestOwnedCallHistory(t *testing.T) {
	f := callRunSetup(t)
	f.messageParent()
	plain, second, call := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for i, id := range []string{plain, second} {
		f.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,from_account_id)
 SELECT $1,app_id,conversation_id,'{}','next','[]',0,'done',0,'USD','console',created_at+make_interval(secs=>$3),from_account_id FROM messages WHERE id=$2`, id, f.message, i+1)
	}
	root := domain.AgentMessageLaunch(f.app, second)
	f.exec(`INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at,conversation_id)
 VALUES($1,$2,$3,$1,$4,'account',$5,'agent_app',now(),$6)`, root, f.Tenant, f.app, f.agent, f.Account, f.conversation)
	f.exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,log_input,log_output)
 VALUES($1,$2,$3,$3,'dify',$4,'another','b','running','[]',now(),'{"task":"second","password":"private-in"}','{"value":"safe","token":"private-out"}')`, call, f.Tenant, root, f.agent)
	f.exec(`INSERT INTO agent_call_messages(id,tenant_id,call_id,sequence,message_key,message_key_digest,fingerprint,kind,payload,log_payload,created_at)
 VALUES(gen_random_uuid(),$1,$2,1,'more','digest','other','supplement','{"text":"private-body"}','{"text":"detail","api_key":"private-key"}',now())`, f.Tenant, call)
	history := "/chat-messages?conversation_id=" + f.conversation
	read := func(path string) map[string]object {
		t.Helper()
		page := f.JSON("GET", path+history, nil, 200)
		raw, _ := json.Marshal(page)
		if strings.Contains(string(raw), "private-") {
			t.Fatal("raw exchange exposed")
		}
		rows := map[string]object{}
		for _, item := range page["data"].([]any) {
			msg := item.(object)
			rows[msg["id"].(string)] = msg
		}
		if len(rows) != 3 || rows[plain]["agent_calls"] != nil {
			t.Fatal("calls on another turn")
		}
		return rows
	}
	exchange := func(row object, id, status string) object {
		t.Helper()
		ds, ok := row["agent_calls"].([]any)
		if !ok || len(ds) != 1 {
			t.Fatal("wrong number of calls", len(ds))
		}
		d := ds[0].(object)
		if d["call_id"] != id || d["status"] != status {
			t.Fatal("wrong direct handoff", d["call_id"], d["status"])
		}
		return d
	}
	for _, path := range []string{"apps/" + f.app, "agent/" + f.agent} {
		rows := read(path)
		exchange(rows[f.message], f.call, "stopped")
		d := exchange(rows[second], call, "running")
		event := d["messages"].([]any)[0].(object)
		if d["input"].(object)["task"] != "second" || d["output"].(object)["value"] != "safe" || event["role"] != "parent" || event["payload"].(object)["text"] != "detail" {
			t.Fatal("wrong content")
		}
	}
	f.exec(`UPDATE agent_calls SET status='succeeded',terminal_at=now() WHERE id=$1`, call)
	exchange(read("agent/" + f.agent)[second], call, "succeeded")
	f.exec(`UPDATE agent_call_parent_runs SET conversation_id=gen_random_uuid() WHERE id=$1`, root)
	rows := read("agent/" + f.agent)
	if rows[second]["agent_calls"] != nil {
		t.Fatal("unrelated conversation appeared")
	}
	exchange(rows[f.message], f.call, "stopped")
}

// spec: agent-v2-conversation-runtime/restrict-agent-logs-without-rbac
func TestAgentBuiltinLogRoles(t *testing.T) {
	f := callRunSetup(t)
	calls := f.messageParent()
	base := "agent/" + f.agent
	logs := base + "/logs"
	messages := logs + "/" + f.conversation + "/messages"
	history := "/chat-messages?conversation_id=" + f.conversation
	detail := "/messages/" + f.message
	setRole := func(role string) {
		f.exec("UPDATE tenant_account_joins SET role=$1 WHERE tenant_id=$2 AND account_id=$3", role, f.Tenant, f.Account)
	}
	for _, role := range []string{"owner", "admin", "editor", "normal", "dataset_operator"} {
		setRole(role)
		status := 200
		limited := role == "normal" || role == "dataset_operator"
		if limited {
			status = 403
		}
		for _, path := range []string{logs, base + "/log-sources", messages, calls, calls + "?call_id=" + f.call} {
			f.JSON("GET", path, nil, status)
		}
		if !limited {
			continue
		}
		forged := uuid.NewString()
		native := logs + "/agent-calls/" + forged
		node := "apps/" + f.flow + "/workflow-app-logs/" + f.run
		for _, path := range []string{logs + "/identity-options", calls + "?call_id=" + forged, calls + "?view=internal_trace&call_id=" + forged, calls + "/" + f.call + "/files/" + forged, native, native + "/children/" + forged + "/files/" + forged, node + "/agent-call-node-executions", node + "/node-executions/" + f.execution + "/agent-calls", node + "/agent-calls/" + f.call + "/files/" + forged, f.preview} {
			f.JSON("GET", path, nil, 403)
		}
		for _, path := range []string{base, "apps/" + f.app} {
			// The console list is an editing surface. Single-message reads
			// remain available only on an owned conversation.
			f.JSON("GET", path+history, nil, 403)
			f.JSON("GET", path+detail, nil, 200)
			f.exec(`UPDATE conversations SET from_account_id=gen_random_uuid() WHERE id=$1`, f.conversation)
			f.JSON("GET", path+history, nil, 403)
			f.JSON("GET", path+detail, nil, 404)
			f.exec(`UPDATE conversations SET from_account_id=$2 WHERE id=$1`, f.conversation, f.Account)
		}
	}
}

// spec: agent-v2-conversation-runtime/open-the-authorized-calling-record
func TestWorkflowCallerRBAC(t *testing.T) {
	f := callRunSetup(t)
	native := f.publishedCaller()
	f.stopAPI()
	var hidden, noAppLog, noAgentLog atomic.Bool
	rbac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Inner-Tenant-Id") != f.Tenant || r.Header.Get("X-Inner-Account-Id") != f.Account {
			t.Error("wrong actor")
			http.Error(w, "actor", http.StatusForbidden)
			return
		}
		out := json.NewEncoder(w)
		switch r.Method + " " + r.URL.Path {
		case "GET /inner/api/rbac/my-permissions":
			_ = out.Encode(object{"workspace": object{"permission_keys": []string{}}})
		case "GET /inner/api/rbac/agents/whitelist/resources":
			agents := []string{f.agent}
			if !hidden.Load() {
				agents = append(agents, f.caller)
			}
			_ = out.Encode(object{"unrestricted": false, "resource_ids": agents})
		case "POST /inner/api/rbac/check-access":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			var allowed bool
			switch {
			case body["scene"] == "agent_log_manage" && body["resource_type"] == "agent" && body["resource_id"] == f.agent:
				allowed = !noAgentLog.Load()
			case body["scene"] == "app_log_and_annotation" && body["resource_type"] == "app" && body["resource_id"] == f.flow:
				allowed = !noAppLog.Load()
			default:
				t.Error("unexpected grant", body["scene"], body["resource_type"], body["resource_id"])
			}
			_ = out.Encode(object{"allowed": allowed})
		default:
			t.Error("unexpected RBAC request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(rbac.Close)
	f.env = append(f.env, "ENTERPRISE_API_SECRET_KEY=test-grants", "RBAC_ENABLED=true", "ENTERPRISE_RBAC_API_URL="+rbac.URL)
	f.start("api")
	check := func(visible bool) {
		t.Helper()
		data := f.JSON("GET", native, nil, 200)
		loc, ok := data["caller_location"].(object)
		if ok != visible || visible && (loc["app_id"] != f.flow || loc["workflow_run_id"] != f.run || loc["node_execution_id"] != f.execution) {
			t.Fatal("wrong upstream navigation", visible, loc)
		}
		if !visible {
			raw, _ := json.Marshal(data)
			for _, id := range []string{f.flow, f.run, f.execution, f.caller} {
				if strings.Contains(string(raw), id) {
					t.Fatal("hidden location leaked")
				}
			}
		}
	}
	check(true)
	hidden.Store(true)
	check(false)
	hidden.Store(false)
	noAppLog.Store(true)
	check(false)
	noAppLog.Store(false)
	check(true)
	noAgentLog.Store(true)
	f.JSON("GET", native, nil, 403)
}
