package conversation_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) callTarget(config string) string {
	h.t.Helper()
	id, version := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agents(id,tenant_id,name,description,scope,source,active_config_snapshot_id,active_config_has_model,created_by)
        VALUES($1,$2,'Research','Draft','roster','agent_app',$3,true,$4)`, id, h.c.Tenant, version, h.c.Account)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,summary,config_snapshot)
        VALUES($1,$2,$3,1,'Published',$4)`, version, h.c.Tenant, id, config)
	h.publishAgent(id, version, 1)
	return id
}

func parentConfig(target string, temporary bool) string {
	raw, _ := json.Marshal(obj{"call_agents": []obj{{"kind": "dify", "agent_id": target}, {"kind": "dify", "agent_id": uuid.NewString()}}, "allow_temporary_agents": temporary})
	config := strings.Replace(agentSoul, "private prompt", "private prompt [\u00a7agent:"+target+"\u00a7]", 1)
	return strings.TrimSuffix(string(raw), "}") + "," + config[1:]
}

func TestAgentCallLaunch(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "accepted", true: "create-failed-after-binding"}[lost], func(t *testing.T) {
			h := newHost(t, greeting)
			h.credentials()
			wf := h.s.Workflows
			wf.AgentShellEnabled = true
			target := h.callTarget(agentSoul)
			id, v := h.nativeApp(parentConfig(target, true))
			h.publishAgent(id, v, 1)
			native := strings.ReplaceAll(uuid.NewString(), "-", "")
			h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runs":
					var req run.AgentRunRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					layer := agentLayer(req, "agent_call")
					token, _ := layer["capability"].(string)
					launch, _, err := run.VerifyCallCapability(wf.Providers.Auth.Config.SecretKey, token, native)
					if err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					p, err := wf.Runs.BindCallRun(r.Context(), launch, native)
					if err != nil || p.Message != req.Key || p.Agent != id || p.Config.Capture == nil || p.Config.Capture.Data["sealed"] == nil || len(p.Config.Targets) != 2 {
						t.Error("invalid parent", err)
					}
					cards, _ := layer["candidates"].([]any)
					b, _ := json.Marshal(req)
					if len(cards) != 1 || cards[0].(obj)["target_id"] != target || layer["allow_temporary"] != true || !strings.Contains(string(b), "Research (call_agent selector="+target+")") || strings.Contains(string(b), "sealed") {
						t.Error("invalid candidate projection", len(cards))
					}
					if lost {
						w.WriteHeader(400)
						return
					}
					_ = json.NewEncoder(w).Encode(run.AgentRun{ID: native, Status: "running"})
				case "/runs/" + native + "/events/sse":
					agentEvent(w, native, "1", "run_succeeded", "", obj{"output": "完成", "session_snapshot": obj{"schema_version": 2, "layers": obj{}}})
				default:
					t.Error(r.URL)
					w.WriteHeader(404)
				}
			})
			frames := h.stream(chatPath, chatBody())
			if !lost && (len(frames) != 2 || frames[0]["answer"] != "完成") {
				t.Fatal(frames)
			}
			if h.count("agent_call_parent_runs WHERE closed_at IS NOT NULL AND native_run_id IS NOT NULL AND config::text NOT LIKE '%private prompt%'") != 1 {
				t.Fatal("parent not closed", frames)
			}
		})
	}
}
