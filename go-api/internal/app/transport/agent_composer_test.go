package transport_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func sharedBody(soul, revision string) string {
	if revision == "" {
		return composerBody(soul)
	}
	return `{"variant":"agent_app","save_strategy":"save_to_current_version","agent_soul":` + soul + `,"expected_config_revision":"` + revision + `"}`
}
func previewTarget(t *testing.T, f *fixture, target string) {
	t.Helper()
	pgtest.Exec(t, f.db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
 SELECT gen_random_uuid(),tenant_id,id,active_config_snapshot_id,2,'publish_draft' FROM agents WHERE id=$1`, target)
	pgtest.Exec(t, f.db, "UPDATE agents SET active_config_is_published=true WHERE id=$1", target)
}

func TestAgentRosterComposer(t *testing.T) {
	f := setup(t)
	source := f.call("POST", "/agent", `{"name":"Editor"}`, 201)
	agent := source["id"].(string)
	path := "/agent/" + agent + "/composer"
	get := func() map[string]any { return f.call("GET", path, "", 200) }
	state := get()
	if state["agent"].(map[string]any)["id"] != agent || state["app_id"] != source["app_id"] || state["active_config_snapshot"].(map[string]any)["version"] != float64(1) || state["config_revision"] != "0" || state["draft"] != nil || state["validation"] != nil || state["active_config_is_published"] != false {
		t.Fatal(state)
	}
	if d := get()["draft"]; d != nil {
		t.Fatal(d)
	}
	f.call("PUT", path, composerBody("{}"), 200)
	first := get()
	if first["config_revision"] == "0" || first["draft"].(map[string]any)["account_id"] != nil || first["active_config_is_published"] != false {
		t.Fatal(first)
	}
	previewTarget(t, f, agent)
	v := f.call("PUT", path, composerBody(`{"prompt":{"system_prompt":"[\u00a7tool:missing\u00a7] [\u00a7knowledge:abc:my docs\u00a7] [\u00a7unknown:abc\u00a7]"}}`), 200)
	findings := v["validation"].(map[string]any)
	if len(findings["warnings"].([]any)) != 2 || findings["knowledge_retrieval_placeholder"].([]any)[0].(map[string]any)["placeholder_name"] != "my docs" || v["active_config_is_published"] != false {
		t.Fatal(v)
	}
	if clean := f.call("PUT", path, composerBody("{}"), 200); clean["active_config_is_published"] != true {
		t.Fatal(clean)
	}
	revision := get()["config_revision"].(string)
	var wg sync.WaitGroup
	statuses := make(chan int, 4)
	for range 4 {
		wg.Go(func() {
			status, _, err := f.send("PUT", path, sharedBody(`{"config_note":"`+uuid.NewString()+`"}`, revision))
			if err != nil {
				t.Error(err)
			}
			statuses <- status
		})
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for code := range statuses {
		counts[code]++
	}
	if counts[200] != 1 || counts[409] != 3 {
		t.Fatal(counts)
	}
	shared := get()
	if shared["config_revision"] == revision {
		t.Fatal(shared)
	}
	build := f.call("POST", "/agent/"+agent+"/build-draft/checkout", "{}", 200)
	if build["agent_soul"].(map[string]any)["config_note"] != shared["agent_soul"].(map[string]any)["config_note"] {
		t.Fatal(build)
	}
}

func TestAgentRosterComposerReplay(t *testing.T) {
	f := setup(t)
	parent := f.call("POST", "/agent", `{"name":"Parent"}`, 201)["id"].(string)
	child := f.call("POST", "/agent", `{"name":"Child"}`, 201)["id"].(string)
	path := "/agent/" + parent + "/composer"
	add := func(id, key, revision string) string {
		return `{"variant":"agent_app","save_strategy":"add_call_agent","candidate_agent_id":"` + id + `","candidate_kind":"dify","expected_config_revision":"` + revision + `","idempotency_key":"` + key + `"}`
	}
	req := add(child, "click", "0")
	f.call("PUT", path, req, 400)
	previewTarget(t, f, child)
	f.call("PUT", path, add(parent, "self", "0"), 400)
	first := f.call("PUT", path, req, 200)
	revision := first["config_revision"].(string)
	if first["candidate_operation"].(map[string]any)["applied"] != true || len(first["agent_soul"].(map[string]any)["call_agents"].([]any)) != 1 {
		t.Fatal(first)
	}
	f.call("PUT", path, composerBody("{}"), 409)
	alias := "/agent/" + strings.ToUpper(parent) + "/composer"
	f.call("PUT", alias, composerBody("{}"), 409)
	if v := f.call("GET", alias, "", 200); v["config_revision"] != revision {
		t.Fatal(v)
	}
	f.call("PUT", path, add(child, "click", revision), 409)
	second := f.call("PUT", path, add(child, "again", revision), 200)
	if second["candidate_operation"].(map[string]any)["applied"] != false {
		t.Fatal(second)
	}
	removed := f.call("PUT", path, sharedBody(`{"call_agents":[]}`, second["config_revision"].(string)), 200)
	replay := f.call("PUT", path, req, 200)
	receipt := replay["candidate_operation"].(map[string]any)
	if receipt["applied"] != true || receipt["config_revision"] != revision || replay["config_revision"] != removed["config_revision"] || len(replay["agent_soul"].(map[string]any)["call_agents"].([]any)) != 0 {
		t.Fatal(replay)
	}
	prompt := `"prompt":{"system_prompt":"[\u00a7agent:` + child + `:output\u00a7]"}`
	linked := f.call("PUT", path, sharedBody("{"+prompt+"}", replay["config_revision"].(string)), 200)
	if len(linked["agent_soul"].(map[string]any)["call_agents"].([]any)) != 1 || len(linked["invalid_call_agent_ids"].([]any)) != 0 {
		t.Fatal(linked)
	}
	unlinked := f.call("PUT", path, sharedBody("{"+prompt+`,"call_agents":[]}`, linked["config_revision"].(string)), 200)
	if invalid := unlinked["invalid_call_agent_ids"].([]any); len(invalid) != 1 || invalid[0] != child {
		t.Fatal(unlinked)
	}
}
