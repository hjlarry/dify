package conversation_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestThoughtOwnershipAndHistory(t *testing.T) {
	h := newHost(t, greeting)
	h.legacy("agent-chat", "instruction")
	ctx := t.Context()
	prepare := func() domain.Turn {
		d, err := h.s.PrepareDirect(ctx, h.req)
		if err != nil {
			t.Fatal(err)
		}
		if err = h.s.Store.AdmitDirect(ctx, &d.Turn, 2); err != nil {
			t.Fatal(err)
		}
		return d.Turn
	}
	store := h.s.Store
	one, two := prepare(), prepare()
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
