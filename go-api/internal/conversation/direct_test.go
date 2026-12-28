package conversation_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) legacy(mode, prompt string) string {
	h.t.Helper()
	id := uuid.NewString()
	h.exec(`INSERT INTO app_model_configs(id,app_id,model,opening_statement,pre_prompt,user_input_form)
 VALUES($1,$2,'{"provider":"langgenius/demo/demo","name":"test-chat","mode":"chat","completion_params":{"temperature":0.4,"stop":["END"]}}','欢迎 {{name}}',$3,'[{"text-input":{"variable":"name","required":true,"max_length":30,"label":"称呼"}}]')`, id, h.req.App, prompt)
	h.exec("UPDATE apps SET mode=$2,app_model_config_id=$3,workflow_id=NULL WHERE id=$1", h.req.App, mode, id)
	h.req.Mode = mode
	return id
}

func TestDirectConfigurationPin(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	old := h.legacy("chat", "v1")
	r := h.req
	r.Inputs = obj{"name": "小王 {{secret}}<|end|>", "secret": "隐私"}
	one, err := h.s.PrepareDirect(ctx, r)
	if err != nil || one.ModelConfig != old || one.Model != "test-chat" || one.Config.Instructions != "v1" || one.Introduction != "欢迎 小王 {secret}" || len(one.Values) != 1 || len(one.Stop) != 1 || one.Stop[0] != "END" || one.Parameters["stop"] != nil || one.Parameters["temperature"] != 0.4 {
		t.Fatal(one, err)
	}
	if err := h.begin(one.Turn); err != nil {
		t.Fatal(err)
	}
	latest := h.legacy("chat", "v2")
	fresh, err := h.s.PrepareDirect(ctx, h.req)
	if err != nil || fresh.ModelConfig != latest || fresh.Config.Instructions != "v2" {
		t.Fatal(fresh, err)
	}
	r.Conversation = one.Conversation
	next, err := h.s.PrepareDirect(ctx, r)
	if err != nil || next.ModelConfig != old || next.Config.Instructions != "v1" || next.Round != 2 {
		t.Fatal(next, err)
	}
	h.exec("DELETE FROM app_model_configs WHERE id=$1", old)
	if _, err = h.s.PrepareDirect(ctx, r); !errors.Is(err, domain.ErrConfig) {
		t.Fatal(err)
	}
	r = h.req
	r.Inputs = obj{}
	if _, err = h.s.PrepareDirect(ctx, r); err == nil {
		t.Fatal("required field omitted")
	}
	r = h.req
	r.Override = json.RawMessage(`{"model":{"provider":"langgenius/demo/demo","name":"new-model"}}`)
	if _, err = h.s.PrepareDirect(ctx, r); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal(err)
	}
	r.Role, r.User, r.Origin = "account", h.c.Account, "debugger"
	draft, err := h.s.PrepareDirect(ctx, r)
	if err != nil || draft.Model != "new-model" || draft.Overrides == "" || !draft.Config.Sources.Enabled {
		t.Fatal(draft, err)
	}
	if h.count("messages") != 1 {
		t.Fatal("prepare wrote messages")
	}
}
func TestDirectAdmissionAndStop(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	h.legacy("chat", "version 1")
	prepare := func() domain.Turn {
		t.Helper()
		d, err := h.s.PrepareDirect(ctx, h.req)
		if err != nil {
			t.Fatal(err)
		}
		return d.Turn
	}
	store := h.s.Store
	old := prepare()
	h.legacy("chat", "version 2")
	if err := store.AdmitDirect(ctx, &old, 1); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	h.exec("UPDATE apps SET max_active_requests=1 WHERE id=$1", h.req.App)
	type response struct {
		turn domain.Turn
		err  error
	}
	ready := make(chan struct{})
	done := make(chan response, 2)
	for range 2 {
		go func(turn domain.Turn) {
			<-ready
			err := store.AdmitDirect(ctx, &turn, 3)
			done <- response{turn, err}
		}(prepare())
	}
	close(ready)
	accepted, rejected := <-done, <-done
	if accepted.err != nil {
		accepted, rejected = rejected, accepted
	}
	if accepted.err != nil || !errors.Is(rejected.err, run.ErrActiveLimit) || h.count("messages") != 1 || h.count("conversations") != 1 || h.count("go_message_tasks") != 1 {
		t.Fatal(accepted.err, rejected.err)
	}
	a := accepted.turn
	other := a
	other.User = uuid.NewString()
	if err := store.StopTask(ctx, other.Caller, a.Task); err != nil {
		t.Fatal(err)
	}
	if stopping, err := store.TaskStopped(ctx, a, true); err != nil || stopping {
		t.Fatal(stopping, err)
	}
	if err := store.StopTask(ctx, a.Caller, a.Task); err != nil {
		t.Fatal(err)
	}
	if stopping, err := store.TaskStopped(ctx, a, false); err != nil || !stopping {
		t.Fatal(stopping, err)
	}
	result := domain.DirectResult{Answer: "部分回答", Usage: provider.EmptyUsage(), Failure: "interrupted"}
	result.Usage.Prompt, result.Usage.Completion = 4, 2
	if _, err := store.FinishDirect(ctx, other, result); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
	m, err := store.FinishDirect(ctx, a, result)
	if err != nil || m.Status != "normal" || m.Answer != result.Answer || h.count("go_message_tasks") != 0 {
		t.Fatal(m, err)
	}
	if _, err := store.FinishDirect(ctx, a, result); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	b, c := prepare(), prepare()
	if err := store.AdmitDirect(ctx, &b, 0); err != nil {
		t.Fatal(err)
	}
	h.exec("UPDATE go_message_tasks SET expires_at=now()-interval '1 second' WHERE task_id=$1", b.Task)
	if _, err := store.TaskStopped(ctx, b, true); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	if err := store.AdmitDirect(ctx, &c, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinishDirect(ctx, b, result); !errors.Is(err, domain.ErrChanged) {
		t.Fatal(err)
	}
	if _, err := store.FinishDirect(ctx, c, result); err != nil {
		t.Fatal(err)
	}
	var ok bool
	err = h.c.Storage.PG.QueryRow(ctx, `SELECT count(*)=3
 AND bool_or(id=$1 AND status='normal' AND answer='部分回答' AND error IS NULL AND message_tokens=4 AND answer_tokens=2)
 AND bool_or(id=$2 AND status='error' AND answer='' AND error='Generation interrupted.')
 AND bool_or(id=$3 AND status='error' AND error='interrupted')
 FROM messages`, a.Message, b.Message, c.Message).Scan(&ok)
	if err != nil || !ok || h.count("go_message_tasks") != 0 {
		t.Fatal(ok, err)
	}
}
