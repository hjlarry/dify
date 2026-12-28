package repo_test

import (
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
	"strings"
	"testing"
)

func TestExistingConversationDefaults(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	e := execution(t, s)
	o := &e.Owner
	o.Mode, o.Conversation = "advanced-chat", uuid.NewString()
	pgtest.Exec(t, s.Pool, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", o.App)
	pgtest.Exec(t, s.Pool, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_end_user_id) VALUES($1,$2,'advanced-chat','chat','{}','normal','api',$3)`, o.Conversation, o.App, o.User)
	const key = "d439a266-8856-565a-baab-95d189b26335"
	if domain.VariableID("old", "counter") != key {
		t.Fatal("legacy storage id changed")
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO workflow_conversation_variables(id,app_id,conversation_id,data) VALUES($1,$2,$3,'{"id":"old","name":"counter","value_type":"integer","value":7}')`, key, o.App, o.Conversation)
	e.Definition.Mode, e.Definition.Type, e.Definition.Conversation = o.Mode, "chat", `{"counter":{"id":"old","name":"counter","value_type":"number","value":0},"other":{"id":"a0a8eaa4-ffbb-4cdf-8b96-81c19fc47d08","name":"other","value_type":"string","value":"new"}}`
	pgtest.Exec(t, s.Pool, "UPDATE workflows SET type='chat',conversation_variables=$2 WHERE id=$1", o.Workflow, e.Definition.Conversation)
	job := dispatch(t, s, e)
	read := func(n int) {
		t.Helper()
		raw, err := s.Conversation(ctx, job)
		var vars map[string]struct{ Value any }
		if err != nil || json.Unmarshal([]byte(raw), &vars) != nil || len(vars) != 2 || vars["counter"].Value != float64(n) || vars["other"].Value != "new" {
			t.Fatal(raw, err)
		}
	}
	read(7)
	h := usecase.NewHistory(s, job, domain.Position{})
	value, _ := engine.NewValue(12)
	err := h.Observe(ctx, engine.Event{RunID: o.Run, Kind: engine.NodeRunVariableUpdated, Writes: []engine.Write{{ID: "old", Selector: engine.Selector{"conversation", "counter"}, Name: "counter", Value: value}}})
	if err != nil {
		t.Fatal(err)
	}
	read(12)
	pgtest.Exec(t, s.Pool, "UPDATE conversations SET from_end_user_id=$1 WHERE id=$2", uuid.NewString(), o.Conversation)
	if raw, err := s.Conversation(ctx, job); !errors.Is(err, domain.ErrNoRun) || strings.Contains(raw, "counter") {
		t.Fatal(raw, err)
	}
}
