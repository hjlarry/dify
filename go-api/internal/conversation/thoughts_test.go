package conversation_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (h *host) activeAgent() domain.Turn {
	h.t.Helper()
	ctx := h.t.Context()
	d, err := h.s.PrepareDirect(ctx, h.req)
	if err != nil {
		h.t.Fatal(err)
	}
	if err = h.s.Store.AdmitDirect(ctx, &d.Turn, 2); err != nil {
		h.t.Fatal(err)
	}
	return d.Turn
}

func TestThoughtOwnershipAndHistory(t *testing.T) {
	h := newHost(t, greeting)
	h.legacy("agent-chat", "instruction")
	ctx := t.Context()
	store := h.s.Store
	one, two := h.activeAgent(), h.activeAgent()
	row := domain.Thought{ID: uuid.NewString(), Message: one.Message, Position: 1}
	if err := store.SaveThought(ctx, one, &row); err != nil {
		t.Fatal(err)
	}
	created := row.Created
	first, second := "alpha", "beta"
	row.Text = "finding"
	row.Usage = provider.EmptyUsage()
	row.Usage.Prompt, row.Usage.Completion, row.Usage.Total = 3, 1, 4
	if err := row.SetCalls([]domain.ToolCall{
		{ID: "call1", Name: "find", Input: json.RawMessage(`{"q":"x"}`), Output: &first, Meta: obj{"private": "a"}},
		{ID: "call2", Name: "find", Input: json.RawMessage(`{"q":"y"}`), Output: &second, Meta: obj{"private": "b"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveThought(ctx, one, &row); err != nil || !row.Created.Equal(created) {
		t.Fatal(err, row.Created, created)
	}
	v := row
	v.Message = two.Message
	if err := store.SaveThought(ctx, two, &v); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	other := one
	other.User = uuid.NewString()
	if err := store.SaveThought(ctx, other, &row); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	ids := []string{one.Message, two.Message}
	if data, err := store.Thoughts(ctx, other, ids); err != nil || len(data) > 0 {
		t.Fatal(data, err)
	}
	data, err := store.Thoughts(ctx, one, ids)
	if err != nil || len(data[one.Message]) != 1 {
		t.Fatal(data, err)
	}
	if prompts := data[one.Message][0].Prompts(); len(prompts) != 3 || prompts[1]["content"] != "alpha" || prompts[2]["content"] != "beta" {
		t.Fatal(prompts)
	}
	reply := domain.DirectResult{Usage: provider.EmptyUsage(), Answer: "done"}
	if _, err = store.FinishDirect(ctx, one, reply); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveThought(ctx, one, &row); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	if err = store.StopTask(ctx, two.Caller, two.Task); err != nil {
		t.Fatal(err)
	}
	v.ID = uuid.NewString()
	if err = store.SaveThought(ctx, two, &v); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	if _, err = store.FinishDirect(ctx, two, reply); err != nil {
		t.Fatal(err)
	}
	result := h.json("GET", "/v1/messages?user=visitor&conversation_id="+one.Conversation, nil, 200)
	raw, _ := json.Marshal(result)
	if h.count("message_agent_thoughts") != 1 || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "alpha") || !strings.Contains(string(raw), "beta") {
		t.Fatal(string(raw))
	}
}

func TestStandaloneAgentToolFiles(t *testing.T) {
	h := newHost(t, greeting)
	h.legacy("agent-chat", "tools")
	ctx := t.Context()
	one, two := h.activeAgent(), h.activeAgent()
	tools, err := h.s.Workflows.MessageTools(one.ToolExecution(), h.s.Store)
	if err != nil || one.Owner().Valid() {
		t.Fatal(err)
	}
	other, err := h.s.Workflows.MessageTools(two.ToolExecution(), h.s.Store)
	if err != nil {
		t.Fatal(err)
	}
	file, err := tools.Files.Store(ctx, "结果.txt", "text/plain", []byte("hello"))
	if err != nil || file.TransferMethod != "tool_file" || file.URL == "" {
		t.Fatal(file, err)
	}
	if data, err := tools.Files.Load(ctx, file, 10); err != nil || string(data) != "hello" {
		t.Fatal(string(data), err)
	}
	if _, err = other.Files.Load(ctx, file, 10); err == nil {
		t.Fatal("read a file from another conversation")
	}
	otherFile, err := other.Files.Store(ctx, "private.txt", "text/plain", []byte("other"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.s.Store.AttachToolFiles(ctx, one, []engine.File{file, otherFile}); !errors.Is(err, domain.ErrFile) || h.count("message_files") != 0 {
		t.Fatal(err)
	}
	ids, err := h.s.Store.AttachToolFiles(ctx, one, []engine.File{file})
	if err != nil || len(ids) != 1 || h.count("message_files") != 1 {
		t.Fatal(ids, err)
	}
	if err = h.s.Store.StopTask(ctx, one.Caller, one.Task); err != nil {
		t.Fatal(err)
	}
	if _, err = tools.Files.Store(ctx, "late.txt", "text/plain", []byte("late")); err == nil || h.count("tool_files") != 2 {
		t.Fatal(err)
	}
	for _, turn := range []domain.Turn{one, two} {
		if _, err = h.s.Store.FinishDirect(ctx, turn, domain.DirectResult{Usage: provider.EmptyUsage()}); err != nil {
			t.Fatal(err)
		}
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+one.Conversation, nil, 200)
	attachments := page["data"].([]any)[0].(obj)["message_files"].([]any)
	if len(attachments) != 1 || attachments[0].(obj)["belongs_to"] != "assistant" || attachments[0].(obj)["id"] != ids[0] || attachments[0].(obj)["url"] == nil {
		t.Fatal(attachments)
	}
}

func TestAgentWorkflowTool(t *testing.T) {
	h := newHost(t, greeting)
	h.legacy("agent-chat", "tools")
	ctx := t.Context()
	turn := h.activeAgent()
	app, id, rev := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES($1,$2,$3,'Flow','workflow',true,true)`, app, h.c.Tenant, rev)
	h.exec(`INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,icon,description,parameter_configuration) VALUES ($1,$2,$3,$4,'flow','','choose','[{"name":"query","form":"llm","description":"Query"}]')`, id, h.c.Tenant, h.c.Account, app)
	insert := func(rev, version, graph string) {
		h.exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'workflow',$5,$6,'{}',now())`, rev, h.c.Tenant, app, h.c.Account, version, graph)
	}
	const graph = `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"variable":"query","type":"text-input","required":true}]}},{"id":"e","data":{"type":"end","outputs":[{"variable":"z","value_selector":["s","query"]},{"variable":"a","value_selector":["sys","workflow_id"]},{"variable":"u","value_selector":["sys","user_id"]}]}}],"edges":[{"source":"s","target":"e"}]}`
	insert(rev, "one", graph)
	rt, err := h.s.Workflows.MessageTools(turn.ToolExecution(), h.s.Store)
	if err != nil {
		t.Fatal(err)
	}
	spec := nodes.ToolSpec{Provider: "workflow", Name: "flow", ID: id}
	bind := func() nodes.AgentFunction {
		t.Helper()
		tool, err := h.s.Workflows.AgentFunction(ctx, turn.Owner(), rt, spec)
		if err != nil || tool.Prompt["description"] != "choose" {
			t.Fatal(err, tool.Prompt)
		}
		return tool
	}
	first := bind()
	next := uuid.NewString()
	insert(next, "two", graph)
	h.exec("UPDATE apps SET workflow_id=$2 WHERE id=$1", app, next)
	check := func(fn nodes.AgentFunction, q, want string) {
		t.Helper()
		obs, err := rt.InvokeFunction(ctx, fn, q)
		if err != nil || obs.Text != `{"z": "`+q+`", "a": "`+want+`", "u": "visitor"}` {
			t.Fatal(obs, err)
		}
	}
	check(first, "甲", rev)
	check(bind(), "乙", next)
	check(first, "丙", rev)
	h.exec("UPDATE tool_workflow_providers SET version='one' WHERE id=$1", id)
	check(bind(), "丁", rev)
	paused := uuid.NewString()
	insert(paused, "three", approval)
	h.exec("UPDATE tool_workflow_providers SET version='three' WHERE id=$1", id)
	if _, err = rt.Resolve(ctx, spec); err == nil {
		t.Fatal("interactive tool was bound")
	}
	h.exec("UPDATE tool_workflow_providers SET tenant_id=$2,version='one' WHERE id=$1", id, uuid.NewString())
	if _, err = rt.Resolve(ctx, spec); !errors.Is(err, provider.ErrMissing) {
		t.Fatal(err)
	}
}
