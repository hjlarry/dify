package conversation_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const childPath = "agent-call/child-runtime"

func (c parentClient) claim(key string) (run.CallWork, obj) {
	c.t.Helper()
	return c.claimTask(key, "查资料")
}

func (c parentClient) claimTask(key, task string) (run.CallWork, obj) {
	c.t.Helper()
	return c.claimFormatted(key, task, "number")
}

func (c parentClient) claimFormatted(key, task, format string) (run.CallWork, obj) {
	c.t.Helper()
	ctx := c.t.Context()
	s := c.s.Workflows.Runs
	accepted := c.op("start", obj{"target_id": c.target, "target_kind": "dify", "idempotency_key": key, "input": task, "output_format": format})
	if accepted["kind"] != "accepted" {
		c.t.Fatal(accepted)
	}
	w, err := s.InspectCall(ctx, accepted["call_id"].(string))
	if err != nil {
		c.t.Fatal(err)
	}
	decision := c.s.Workflows.DecideCall(ctx, w)
	if decision.Snapshot == "" || decision.Denied != "" || decision.Slots < 1 {
		c.t.Fatal(decision)
	}
	decision.Lease, decision.Retry = time.Minute, time.Second
	claimed, err := s.ClaimCall(ctx, w, decision)
	if err != nil || claimed.Token == "" {
		c.t.Fatal(err)
	}
	return claimed, obj{"call_id": claimed.ID, "dispatch_token": claimed.Token, "run_id": strings.ReplaceAll(uuid.NewString(), "-", "")}
}

func (c parentClient) child(owner obj, action string, extra obj, want int) obj {
	c.t.Helper()
	body := maps.Clone(owner)
	body["action"] = action
	maps.Copy(body, extra)
	raw := c.inner(childPath, "test-inner", body, want)
	if want != 200 {
		return nil
	}
	var result obj
	if err := json.Unmarshal(raw, &result); err != nil {
		c.t.Fatal(err)
	}
	return result
}

func TestAgentCallChildRuntime(t *testing.T) {
	c := newHost(t, greeting).parentClient()
	w, owner := c.claim("child")
	ref := obj{"call_id": w.ID}
	if got := c.child(owner, "read", nil, 200); got["kind"] != "pending" {
		t.Fatal(got)
	}
	if err := c.s.Workflows.Runs.StartCall(t.Context(), w.CallPermit, owner["run_id"].(string)); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"run_id", "call_id", "dispatch_token"} {
		c.child(owner, "read", obj{k: uuid.NewString()}, 404)
	}
	for _, bad := range []obj{{"message_key": "first", "question": " "}, {"question": "why"}, {"tenant_id": c.owner.Tenant}} {
		c.child(owner, "request_input", bad, 400)
	}
	for range 2 {
		got := c.child(owner, "request_input", obj{"message_key": "first", "question": "哪些地区？", "completed_work": "整理了列表"}, 200)
		if got["sequence"] != float64(1) || got["output_format"] != "number" {
			t.Fatal(got)
		}
	}
	if got := c.op("wait", ref); got["kind"] != "actionable" || got["payload"].(obj)["question"] != "哪些地区？" {
		t.Fatal(got)
	}
	if got := c.op("supplement", obj{"call_id": w.ID, "question_sequence": 1, "idempotency_key": "answer", "unavailable": true}); got["sequence"] != float64(2) {
		t.Fatal(got)
	}
	if got := c.child(owner, "try_finalize", nil, 200); got["kind"] != "closed" {
		t.Fatal(got)
	}
	got := c.child(owner, "read", nil, 200)
	msg := got["messages"].([]any)[0].(obj)
	if msg["unavailable"] != true || msg["question_sequence"] != float64(1) || msg["payload"] != "Parent cannot provide the requested information." || got["next_sequence"] != float64(2) {
		t.Fatal(got)
	}
	if got := c.child(owner, "try_finalize", obj{"after_sequence": 2}, 200); got["kind"] != "closed" {
		t.Fatal(got)
	}
	if got := c.op("stop", ref); got["kind"] != "stop_requested" {
		t.Fatal(got)
	}
	if got := c.child(owner, "read", nil, 200); got["kind"] != "closed" {
		t.Fatal(got)
	}
	work, other := c.claim("another")
	if err := c.s.Workflows.Runs.StartCall(t.Context(), work.CallPermit, other["run_id"].(string)); err != nil {
		t.Fatal(err)
	}
	c.child(other, "request_input", obj{"message_key": "expire", "question": "when?"}, 200)
	if got := c.child(other, "expire_input", obj{"question_sequence": 1}, 200); got["kind"] != "expired" {
		t.Fatal(got)
	}
}

func (c parentClient) stageTool(native string) (string, string) {
	c.t.Helper()
	id, key := uuid.NewString(), "tools/"+uuid.NewString()
	if err := c.s.Workflows.Knowledge.Files.Objects.Create(c.t.Context(), key, []byte("abc")); err != nil {
		c.t.Fatal(err)
	}
	c.exec(`INSERT INTO tool_files(id,user_id,tenant_id,file_key,mimetype,name,size,agent_run_id)
        VALUES($1,$2,$3,$4,'text/plain','result.txt',3,$5)`, id, c.owner.User, c.owner.Tenant, key, native)
	return engine.FileReference(id), key
}

func TestAgentCallChildFiles(t *testing.T) {
	c := newHost(t, greeting).parentClient()
	c.exec(`UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1`, c.target, strings.Replace(agentSoul, `"type":"text"`, `"type":"file-list"`, 1))
	ctx := t.Context()
	w, owner := c.claim("child")
	native := owner["run_id"].(string)
	if err := c.s.Workflows.Runs.StartCall(ctx, w.CallPermit, native); err != nil {
		t.Fatal(err)
	}
	c.child(owner, "publish_artifact", obj{"reference": "x", "variable_name": "a", "variable_type": "array[file]"}, 400)
	c.child(owner, "read", obj{"variable_name": "bad"}, 400)
	attachment, key := c.stageTool(c.native)
	another, _ := c.stageTool(uuid.NewString())
	reply := obj{"call_id": w.ID, "idempotency_key": "reply", "input": "summary", "material_ids": []string{another}, "proactive": true}
	if got := c.op("supplement", reply); got["reason"] != "material_scope_unavailable" {
		t.Fatal(got)
	}
	reply["material_ids"] = []string{attachment}
	if got := c.op("supplement", reply); got["sequence"] != float64(1) {
		t.Fatal(got)
	}
	if got := c.child(owner, "try_finalize", nil, 200); got["kind"] != "review" {
		t.Fatal(got)
	}
	read := func() obj {
		got := c.child(owner, "read", nil, 200)
		if got["kind"] != "ready" || len(got["messages"].([]any)) != 1 {
			t.Fatal(got)
		}
		return got["messages"].([]any)[0].(obj)
	}
	if m := read(); m["materials"].([]any)[0].(obj)["reference"] != attachment || m["material_status"] != nil {
		t.Fatal(m)
	}
	if err := c.s.Workflows.Knowledge.Files.Objects.Remove(ctx, key); err != nil {
		t.Fatal(err)
	}
	if m := read(); len(m["materials"].([]any)) > 0 || m["material_status"] != "material_unavailable" || m["payload"] != "summary" {
		t.Fatal(m)
	}
	if got := c.child(owner, "publish_artifact", obj{"reference": another}, 200); got["reason"] != "permission_denied" {
		t.Fatal(got)
	}
	ref, _ := c.stageTool(native)
	out := c.child(owner, "publish_artifact", obj{"reference": ref, "variable_name": " report ", "variable_type": "file"}, 200)
	if out["kind"] != "published" || out["file"].(obj)["reference"] != ref {
		t.Fatal(out)
	}
	if got := c.op("query", obj{"call_id": w.ID}); got["files"].([]any)[0].(obj)["reference"] != ref {
		t.Fatal(got)
	}
	if got := c.child(owner, "try_finalize", obj{"after_sequence": 1}, 200); got["kind"] != "sealed" {
		t.Fatal(got)
	}
}

// spec: agent-v2-conversation-runtime/keep-the-original-task-title-across-follow-ups
func TestPrepareAgentCall(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	c := h.parentClient()
	c.connectAgent(nil)
	ctx := t.Context()
	wf := c.s.Workflows
	title := strings.Repeat("查资料 📦", 70)
	w, _ := c.claimTask("prepare", title+"\r\nsecond line")
	changed := w
	changed.Record.Input = json.RawMessage(`"forged"`)
	req, err := wf.PrepareCall(ctx, changed)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err = h.c.Storage.PG.QueryRow(ctx, "SELECT name FROM conversations WHERE id=$1", w.Record.Context).Scan(&stored); err != nil || stored != string([]rune(title)[:255]) {
		t.Fatal(stored, err)
	}
	agent := agentLayer(req, "agent_call_child")
	identity := agentLayer(req, "execution_context")
	if req.Key != w.AdmissionKey() || agent["call_id"] != w.ID || agent["dispatch_token"] != w.Token ||
		identity["app_id"] == w.Parent.App || identity["agent_id"] != c.target || identity["conversation_id"] != w.Record.Context ||
		identity["user_id"] != w.Parent.User || req.Metadata["agent_call"].(obj)["parent_run_id"] != w.Parent.ID {
		t.Fatal("wrong delegated execution context")
	}
	raw, _ := json.Marshal(req)
	if !strings.Contains(string(raw), "single finite JSON number") || !strings.Contains(string(raw), "查资料") || strings.Contains(string(raw), c.capability) || strings.Contains(string(raw), w.Parent.Conversation) {
		t.Fatal("wrong child prompt or inherited private state")
	}
	c.exec("UPDATE apps SET enable_api=false WHERE id=$1", w.Parent.App)
	if _, err = wf.PrepareCall(ctx, w); err != run.ErrCallParentDenied {
		t.Fatal("revoked parent", err)
	}
	c.exec("UPDATE apps SET enable_api=true WHERE id=$1", w.Parent.App)
	if err = wf.Runs.StopCall(ctx, w.Parent, w.ID, "stop_requested"); err != nil {
		t.Fatal(err)
	}
	if _, err = wf.PrepareCall(ctx, w); err != run.ErrCallInactive {
		t.Fatal("stopped", err)
	}
}
