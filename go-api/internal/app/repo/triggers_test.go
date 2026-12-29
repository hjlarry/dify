package repo_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAtomicTriggerPublication(t *testing.T) {
	ctx := t.Context()
	s, scope := fixture(t)
	var err error
	scope.App, err = s.Create(ctx, scope, domain.Metadata{Name: "events", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var hash *string
	save := func(graph string) {
		t.Helper()
		next, err := s.SaveDraft(ctx, scope, domain.Draft{Graph: json.RawMessage(graph), Features: json.RawMessage("{}"), Hash: hash})
		if err != nil {
			t.Fatal(err)
		}
		hash = &next.Hash
	}
	publish := func() string {
		t.Helper()
		c, err := s.Publish(ctx, scope, domain.Mark{}, domain.PublishPolicy{})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	one := func(query string) string {
		t.Helper()
		var v string
		if err := s.Pool.QueryRow(ctx, query, scope.App).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	counts := func(want string) {
		t.Helper()
		got := one(`SELECT concat((SELECT count(*) FROM app_triggers WHERE app_id=$1),'/',
  (SELECT count(*) FROM workflow_webhook_triggers WHERE app_id=$1),'/',
  (SELECT count(*) FROM workflow_schedule_plans WHERE app_id=$1),'/',
  (SELECT count(*) FROM workflow_plugin_triggers WHERE app_id=$1))`)
		if got != want {
			t.Fatal(got, want)
		}
	}
	const graph = `{"nodes":[{"id":"h","data":{"type":"trigger-webhook","title":"hook"}},
 {"id":"p","data":{"type":"trigger-plugin","provider_id":"acme/demo","event_name":"received","subscription_id":"sub-a"}},
 {"id":"s","data":{"type":"trigger-schedule","frequency":"daily","visual_config":{"time":"10:25 AM"},"timezone":"Asia/Shanghai"}}],"edges":[]}`
	const address = "SELECT webhook_id FROM workflow_webhook_triggers WHERE app_id=$1"
	save(graph)
	counts("0/1/0/0")
	url := one(address)
	if len(url) != 24 {
		t.Fatal(len(url))
	}
	original := publish()
	counts("3/1/1/1")
	if one("SELECT cron_expression FROM workflow_schedule_plans WHERE app_id=$1 AND next_run_at>now() AT TIME ZONE 'UTC'") != "25 10 * * *" {
		t.Fatal("incorrect visual schedule")
	}
	pgtest.Exec(t, s.Pool, `UPDATE app_triggers SET status='disabled' WHERE app_id=$1 AND node_id='h'`, scope.App)
	renamed := strings.NewReplacer(`"hook"`, `"renamed"`, "sub-a", "sub-b").Replace(graph)
	save(strings.Replace(renamed, "Asia/Shanghai", "Invalid/Zone", 1))
	if _, err = s.Publish(ctx, scope, domain.Mark{}, domain.PublishPolicy{}); err == nil {
		t.Fatal("invalid schedule published")
	}
	const subscription = "SELECT subscription_id FROM workflow_plugin_triggers WHERE app_id=$1"
	if one("SELECT workflow_id::text FROM apps WHERE id=$1") != original || one(subscription) != "sub-a" || one("SELECT count(*)::text FROM workflows WHERE app_id=$1 AND version!='draft'") != "1" {
		t.Fatal("partial publication")
	}
	save(renamed)
	publish()
	counts("3/1/1/1")
	if one(address) != url || one(subscription) != "sub-b" || one("SELECT title||status FROM app_triggers WHERE app_id=$1 AND node_id='h'") != "renameddisabled" {
		t.Fatal("trigger binding or status lost")
	}
	save(`{"nodes":[{"id":"start","data":{"type":"start"}}],"edges":[]}`)
	counts("3/1/1/1")
	publish()
	counts("0/0/0/0")
	if _, err = s.Restore(ctx, scope, original); err != nil {
		t.Fatal(err)
	}
	counts("0/1/0/0")
	if one(address) == url {
		t.Fatal("retired URL was revived")
	}
	publish()
	counts("3/1/1/1")
	if err = s.Remove(ctx, scope); err != nil {
		t.Fatal(err)
	}
	counts("0/0/0/0")
}
