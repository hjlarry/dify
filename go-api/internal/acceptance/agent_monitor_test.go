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
	agent, app, caller, flow, workflow, conversation, message, source string
}

func monitorSetup(t *testing.T) monitorFixture {
	t.Helper()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	const secret = "test-log-sources"
	d.env = append(d.env, "SECRET_KEY="+secret)
	d.start("api")
	d.Login()
	target := d.JSON("POST", "agent", object{"name": "Writer"}, 201)
	parent := d.JSON("POST", "agent", object{"name": "Assistant"}, 201)
	m := monitorFixture{deployment: d, agent: target["id"].(string), app: target["app_id"].(string), caller: parent["id"].(string), workflow: uuid.NewString(), conversation: uuid.NewString(), message: uuid.NewString()}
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
