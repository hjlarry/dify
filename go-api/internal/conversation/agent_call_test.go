package conversation_test

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (h *host) callTarget(config string) string {
	h.t.Helper()
	id, version := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id,active_config_has_model,created_by)
        VALUES($1,$2,'Research','Draft','','roster','agent_app',$3,true,$4)`, id, h.c.Tenant, version, h.c.Account)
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

const parentPath = "agent-call/runtime"

type parentClient struct {
	*host
	owner                      run.CallParent
	target, native, capability string
}

func (h *host) parentClient() parentClient {
	h.t.Helper()
	return h.parentWithUploads(nil)
}

func (h *host) parentWithUploads(files []engine.File) parentClient {
	h.t.Helper()
	ctx := h.t.Context()
	target := h.callTarget(agentSoul)
	config := parentConfig(target, false)
	turn, _ := h.callbackTurn(config)
	v, err := h.s.Store.AgentVersion(ctx, turn)
	if err != nil {
		h.t.Fatal(err)
	}
	session, err := h.s.Workflows.AgentSessions(&allocating{}).Open(ctx, v.Scope(turn))
	if err != nil {
		h.t.Fatal(err)
	}
	soul, err := run.ParseAgentSoul(config)
	if err != nil {
		h.t.Fatal(err)
	}
	req := nodes.NativeRequest{Session: session, Soul: soul, InvokeFrom: turn.Origin}
	if tracer := h.s.Workflows.Admission.Tracing; tracer != nil {
		req.Tracing = tracer.PrepareAgent(ctx, session.Scope, session.Agent, "parent-session", 0)
	}
	launch, layer, _, err := h.s.Workflows.LaunchCalls(ctx, req, nil, files)
	if err != nil {
		h.t.Fatal(err)
	}
	native := strings.ReplaceAll(uuid.NewString(), "-", "")
	if err = h.s.Workflows.BindCalls(ctx, launch, native); err != nil {
		h.t.Fatal(err)
	}
	return parentClient{host: h, owner: launch.Parent, target: target, native: native, capability: layer.Config["capability"].(string)}
}

func (c parentClient) op(action string, extra obj) obj {
	c.t.Helper()
	body := obj{"capability": c.capability, "run_id": c.native, "action": action}
	maps.Copy(body, extra)
	data := c.inner(parentPath, "test-inner", body, 200)
	var out obj
	if err := json.Unmarshal(data, &out); err != nil {
		c.t.Fatal(err)
	}
	return out
}
func (c parentClient) start(key string) obj {
	c.t.Helper()
	return c.op("start", obj{"target_kind": "dify", "target_id": c.target, "input": obj{"task": "查资料"}, "idempotency_key": key})
}

func TestAgentCallRuntime(t *testing.T) {
	c := newHost(t, greeting).parentClient()
	body := obj{"action": "pending", "capability": c.capability, "run_id": c.native}
	c.inner(parentPath, "", body, 404)
	for k, v := range map[string]any{"target_kind": "unknown", "after_sequence": -1, "question_sequence": 0, "tenant_id": c.owner.Tenant} {
		invalid := maps.Clone(body)
		invalid[k] = v
		c.inner(parentPath, "test-inner", invalid, 400)
	}
	for k, v := range map[string]any{"run_id": uuid.NewString(), "capability": strings.Repeat("a", 101)} {
		invalid := maps.Clone(body)
		invalid[k] = v
		c.inner(parentPath, "test-inner", invalid, 404)
	}
	if got := c.op("pending", nil); len(got) != 1 || len(got["results"].([]any)) != 0 {
		t.Fatal(got)
	}
	if got := c.op("start", obj{"target_kind": "dify", "target_id": uuid.NewString(), "idempotency_key": "a"}); got["reason"] != "target_not_configured" {
		t.Fatal(got)
	}
	if got := c.op("start", obj{"target_kind": "temporary", "target_id": uuid.NewString(), "idempotency_key": "b"}); got["reason"] != "temporary_agents_disabled" {
		t.Fatal(got)
	}
	accepted := c.start("test")
	if accepted["kind"] != "accepted" || accepted["target_id"] != c.target {
		t.Fatal(accepted)
	}
	id := accepted["call_id"].(string)
	ref := obj{"call_id": id}
	if got := c.op("wait", ref); got["kind"] != "pending" {
		t.Fatal(got)
	}
	if got := c.op("query", ref); got["kind"] != "call" || got["status"] != "queued" || got["delivery_token"] != nil || got["consumed"] != false || got["context_id"] != accepted["context_id"] {
		t.Fatal(got)
	} else if _, err := time.Parse(time.RFC3339Nano, got["status_details"].(obj)["deadline_at"].(string)); err != nil {
		t.Error(err)
	}
	if got := c.op("query", obj{"call_id": uuid.NewString()}); got["reason"] != "call_unavailable" {
		t.Fatal(got)
	}
	if got := c.op("continue", obj{"target_kind": "dify", "target_id": c.target, "idempotency_key": "resume", "previous_call_id": id}); got["reason"] != "previous_call_not_finished" {
		t.Fatal(got)
	}
	if got := c.op("stop", ref); got["kind"] != "stop_requested" || got["call_ids"].([]any)[0] != id {
		t.Fatal(got)
	}
	offer := c.op("wait", ref)
	if offer["kind"] != "terminal" || offer["result"].(obj)["status"] != "not_executed" || offer["delivery_token"] == nil {
		t.Fatal(offer)
	}
	if got := c.op("pending", nil); got["results"].([]any)[0].(obj)["delivery_token"] != offer["delivery_token"] {
		t.Fatal(got)
	}
	if got := c.op("try_finalize", obj{"seen_results": []obj{{"call_id": id, "delivery_token": offer["delivery_token"]}}}); got["kind"] != "sealed" {
		t.Fatal(got)
	}
	if got := c.op("close", nil); got["kind"] != "closed" {
		t.Fatal(got)
	}
	if got := c.start("test"); got["call_id"] != id || c.count("agent_calls") != 1 {
		t.Fatal(got)
	}
	if got := c.start("later"); got["reason"] != "parent_not_active" {
		t.Fatal(got)
	}
}

// spec: agent-v2-conversation-runtime/offer-vision-uploads-to-a-delegating-parent
func TestAgentSelectsUploadedImage(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	h.credentials()
	h.connectAgent(nil)
	files := h.s.Workflows.Knowledge.Files
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	image := func(name string) engine.File {
		t.Helper()
		u, err := files.Save(ctx, knowledge.Scope{Tenant: h.c.Tenant, Account: h.c.Account}, knowledge.FileInput{Name: name, Media: "image/png", Data: png}, false)
		if err != nil {
			t.Fatal(err)
		}
		return engine.File{Type: "image", MIMEType: "image/png", TransferMethod: "local_file", Reference: u.ID, Filename: name, Extension: ".png"}
	}
	first, second, other := image("one.png"), image("two.png"), image("other.png")
	second.Reference = engine.FileReference(second.Reference)
	c := h.parentWithUploads([]engine.File{first, second})
	c.exec(`UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1`, c.target, strings.Replace(agentSoul, `"type":"text"`, `"type":"file-list"`, 1))
	start := func(ref string) obj {
		t.Helper()
		return c.op("start", obj{"target_id": c.target, "target_kind": "dify", "idempotency_key": uuid.NewString(), "input": "检查图片", "material_ids": []string{ref}})
	}
	if r := start(other.Reference); r["reason"] != "material_scope_unavailable" {
		t.Fatal("ungranted upload", r)
	}
	accepted := start(second.Reference)
	if accepted["kind"] != "accepted" {
		t.Fatal(accepted)
	}
	wf := h.s.Workflows
	w, err := wf.Runs.InspectCall(ctx, accepted["call_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	d := wf.DecideCall(ctx, w)
	d.Lease, d.Retry = time.Minute, time.Second
	w, err = wf.Runs.ClaimCall(ctx, w, d)
	if err != nil || w.Token == "" {
		t.Fatal("claim", d.Denied, err)
	}
	req, err := wf.PrepareCall(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	parts, ok := agentLayer(req, "agent_app_user_prompt")["files"].([]any)
	if !ok || len(parts) != 1 || parts[0].(obj)["filename"] != second.Filename {
		t.Fatal("wrong selected material", parts)
	}
	raw, _ := json.Marshal(req)
	for _, value := range []string{first.Filename, first.Reference, engine.FileReference(first.Reference), other.Filename, other.Reference} {
		if strings.Contains(string(raw), value) {
			t.Fatal("child received an unselected file")
		}
	}
}
