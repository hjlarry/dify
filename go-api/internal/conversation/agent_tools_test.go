package conversation_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestNativeProviderTools(t *testing.T) {
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "management/tool" {
			return false
		}
		lookupDeclaration(w)
		return true
	})
	api, mcp := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer)
 VALUES ($1,$2,$3,'api','{}','openapi','[{"operation_id":"search"},{"operation_id":"detail"}]','','{}','','')`, api, h.c.Tenant, h.c.Account)
	h.exec(`INSERT INTO tool_mcp_providers(id,tenant_id,user_id,name,server_identifier,server_url,server_url_hash,authed,tools)
 VALUES ($1,$2,$3,'mcp','server','opaque','hash',true,'[{"name":"mcp_echo"}]')`, mcp, h.c.Tenant, h.c.Account)
	var soul run.AgentSoul
	soul.Tools.Dify = []obj{
		{"provider_type": "builtin", "provider_id": mock.Provider, "credential_type": "unauthorized"},
		{"provider_type": "api", "provider_id": api},
		{"provider_type": "mcp", "provider_id": mcp, "credential_type": "unauthorized"},
	}
	tools, err := h.s.Workflows.AgentTools(t.Context(), h.c.Tenant, soul)
	if err != nil || len(tools) != 4 || tools[0].Name != "lookup" || tools[1].Name != "search" || tools[2].Name != "detail" || tools[3].Name != "mcp_echo" || tools[3].ID != "server" {
		t.Fatal(tools, err)
	}
	soul.Tools.Dify = soul.Tools.Dify[1:]
	if _, err = h.s.Workflows.AgentTools(t.Context(), uuid.NewString(), soul); err == nil {
		t.Fatal("foreign provider expanded")
	}
}

func nativeTools(kind string) string {
	provider := "demo"
	if kind == "plugin" {
		provider = mock.Provider
	}
	return strings.Replace(agentSoul, `"model":{`, `"tools":{"dify_tools":[
 {"provider_type":"`+kind+`","provider_id":"`+provider+`","tool_name":"lookup","credential_type":"unauthorized","runtime_parameters":{"fixed":"server"},"max_calls_per_run":2},
 {"provider_type":"plugin","provider_id":"missing","enabled":false}
 ]},"model":{`, 1)
}

func (h *host) backendRun(config string, handler func(http.ResponseWriter, *http.Request, run.AgentRunRequest)) {
	h.t.Helper()
	id, version := h.nativeApp(config)
	h.publishAgent(id, version, 1)
	requests := make(chan run.AgentRunRequest, 1)
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var req run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				h.t.Error(err)
				w.WriteHeader(400)
				return
			}
			requests <- req
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "native", Status: "running"})
		case "/runs/native/events/sse":
			select {
			case req := <-requests:
				handler(w, r, req)
			default:
				h.t.Error("unexpected agent reconnect")
				w.WriteHeader(400)
			}
		default:
			h.t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
}
func agentLayer(r run.AgentRunRequest, name string) obj {
	for _, layer := range r.Composition.Layers {
		if layer.Name == name {
			return layer.Config
		}
	}
	return nil
}

func (h *host) captureAgent(config string) run.AgentRunRequest {
	h.t.Helper()
	received := make(chan run.AgentRunRequest, 1)
	h.backendRun(config, func(w http.ResponseWriter, _ *http.Request, req run.AgentRunRequest) {
		received <- req
		agentEvent(w, "native", "1", "run_succeeded", "", obj{"output": "完成", "session_snapshot": obj{"schema_version": 2, "layers": obj{}}})
	})
	events := h.stream(chatPath, chatBody())
	if len(events) != 2 || events[0]["answer"] != "完成" || events[1]["event"] != "message_end" {
		h.t.Fatal(events)
	}
	return <-received
}
func toolHost(t *testing.T, invoke func(http.ResponseWriter, mock.Call)) *host {
	t.Helper()
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		switch c.Path {
		case "management/tool":
			lookupDeclaration(w)
			return true
		case "dispatch/tool/invoke":
			if invoke == nil {
				t.Error("unrequested tool invocation")
				w.WriteHeader(500)
			} else {
				invoke(w, c)
			}
			return true
		}
		return false
	})
	h.credentials()
	return h
}

func TestNativeToolLayers(t *testing.T) {
	for _, kind := range []string{"builtin", "plugin"} {
		t.Run(kind, func(t *testing.T) {
			h := toolHost(t, nil)
			req := h.captureAgent(nativeTools(kind))
			layer := "core_tools"
			if kind == "plugin" {
				layer = "tools"
			}
			list := agentLayer(req, layer)["tools"].([]any)
			cfg := list[0].(obj)
			if len(list) != 1 || cfg["tool_name"] != "lookup" || cfg["max_calls_per_run"] != float64(2) || cfg["runtime_parameters"].(obj)["fixed"] != "server" {
				t.Fatal(cfg)
			}
			if kind == "plugin" && (cfg["plugin_unique_identifier"] != mock.Identifier || cfg["provider"] != "demo" || cfg["credentials"] == nil) {
				t.Fatal(cfg)
			}
			if kind == "builtin" && (cfg["provider_id"] != "demo" || cfg["credentials"] != nil) {
				t.Fatal(cfg)
			}
			props := cfg["parameters_json_schema"].(obj)["properties"].(obj)
			if len(props) != 1 || props["query"] == nil {
				t.Fatal(props)
			}
		})
	}
}

const nativeDraftGraph = `{"nodes":[{"id":"s","data":{"type":"start"}},
 {"id":"native","data":{"type":"agent-v2","version":"2","agent_node_kind":"dify_agent","agent_task":"ignore this"}},
 {"id":"reply","data":{"type":"answer","answer":"{{#native.text#}}"}}],"edges":[{"source":"s","target":"native"},{"source":"native","target":"reply"}]}`

func TestAgentStandaloneNodeCallback(t *testing.T) {
	h := toolHost(t, nil)
	wf, agent, snap := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'chat','draft',$5,'{}',now())`, wf, h.c.Tenant, h.req.App, h.c.Account, nativeDraftGraph)
	h.exec(`INSERT INTO agents(id,tenant_id,name,description,scope,source,app_id,workflow_node_id) VALUES ($1,$2,'Helper','','workflow_only','workflow_node',$3,'native')`, agent, h.c.Tenant, h.req.App)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,1,$4)`, snap, h.c.Tenant, agent, nativeTools("builtin"))
	h.exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'native','inline_agent',$4,$5,'{"workflow_prompt":"Do it"}','draft')`, h.c.Tenant, h.req.App, wf, agent, snap)
	caller := make(chan domain.AgentCaller, 1)
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var req run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			wire := agentLayer(req, "execution_context")
			if wire["workflow_run_id"] != nil || wire["agent_mode"] != "single_step" || agentLayer(req, "core_tools") == nil {
				t.Error(wire)
			}
			raw, _ := json.Marshal(wire)
			var c domain.AgentCaller
			if err := json.Unmarshal(raw, &c); err != nil {
				t.Error(err)
			}
			caller <- c
			if _, err := h.s.Store.AgentAccess(r.Context(), c); err != nil {
				t.Error("live callback", err, c)
			}
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "work", Status: "running"})
		case "/runs/work/events/sse":
			agentEvent(w, "work", "1", "run_succeeded", "", obj{"session_snapshot": obj{"schema_version": 2, "layers": obj{}}, "output": "done"})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	p := run.Principal{Tenant: h.c.Tenant, App: h.req.App, User: h.c.Account, Role: "account"}
	raw, err := h.s.Workflows.SingleNode(t.Context(), workflow.Request{Target: run.Target{Principal: p, Draft: true}, Origin: "debugger", Inputs: obj{}}, "native")
	var result obj
	if err != nil || json.Unmarshal(raw, &result) != nil || result["status"] != "succeeded" || len(caller) != 1 || strings.Contains(string(raw), "private prompt") || strings.Contains(string(raw), "server") {
		t.Fatal(err, string(raw))
	}
	if _, err = h.s.Store.AgentAccess(t.Context(), <-caller); err == nil || h.count("workflow_runs") != 0 {
		t.Fatal("completed standalone execution accepted")
	}
}
