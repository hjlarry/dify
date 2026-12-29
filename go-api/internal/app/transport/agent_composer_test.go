package transport_test

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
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

type agentPlan struct {
	commercial.CommunityPorts
	plan string
}

func (p agentPlan) Plans(_ context.Context, ids []string) (map[string]string, error) {
	return map[string]string{ids[0]: p.plan}, nil
}

func TestAgentRosterVersions(t *testing.T) {
	f := setup(t)
	agent := f.call("POST", "/agent", `{"name":"Edit"}`, 201)["id"].(string)
	path := "/agent/" + agent
	versions := path + "/versions"
	baseline := f.call("GET", path+"/composer", "", 200)["active_config_snapshot"].(map[string]any)["id"].(string)
	if got := f.call("GET", versions, "", 200); len(got["data"].([]any)) != 0 {
		t.Fatal(got)
	}
	f.call("GET", versions+"/"+baseline, "", 404)
	f.call("POST", versions+"/"+baseline+"/restore", "", 404)
	one, two := uuid.NewString(), uuid.NewString()
	for i, id := range []string{one, two} {
		pgtest.Exec(t, f.db, `INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot,version_note,created_by) VALUES($1,$2,$3,$4,$5,$6,$7)`, id, f.tenant, agent, i+2, `{"config_note":"`+id+`"}`, "v"+id, f.account)
		pgtest.Exec(t, f.db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES(gen_random_uuid(),$1,$2,$3,$4,'publish_draft')`, f.tenant, agent, id, i+2)
	}
	pgtest.Exec(t, f.db, `UPDATE agents SET active_config_snapshot_id=$1,active_config_is_published=true WHERE id=$2`, two, agent)
	list := f.call("GET", versions, "", 200)["data"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["id"] != two || list[1].(map[string]any)["display_version"] != float64(1) || list[1].(map[string]any)["snapshot_version"] != float64(2) {
		t.Fatal(list)
	}
	detail := f.call("GET", versions+"/"+one, "", 200)
	if detail["version_note"] != "v"+one || detail["config_snapshot"].(map[string]any)["config_note"] != one || len(detail["revisions"].([]any)) != 1 {
		t.Fatal(detail)
	}
	f.call("POST", path+"/build-draft/checkout", "{}", 200)
	f.auth.Config.Edition = "CLOUD"
	f.auth.SaaS = agentPlan{plan: "sandbox"}
	// Access tokens are bound to the issuing edition.
	f.call("POST", "/login", `{"email":"owner@example.test","password":"`+base64.StdEncoding.EncodeToString([]byte("Pass123456!"))+`"}`, 200)
	restore := versions + "/" + one + "/restore"
	f.call("POST", restore, "", 403)
	f.auth.SaaS = agentPlan{plan: "team"}
	out := f.call("POST", restore, "", 200)
	if out["active_config_snapshot_id"] != two || out["restored_version_id"] != one {
		t.Fatal(out)
	}
	after := f.call("GET", path+"/composer", "", 200)
	if after["agent_soul"].(map[string]any)["config_note"] != one || after["config_revision"] == "0" || after["active_config_is_published"] != false || out["draft_config_id"] != after["draft"].(map[string]any)["id"] {
		t.Fatal(after)
	}
	if v := f.call("GET", path+"/build-draft", "", 200); v["agent_soul"].(map[string]any)["config_note"] != two {
		t.Fatal(v)
	}
	f.call("POST", versions+"/"+two+"/restore", "", 200)
	if v := f.call("GET", path+"/composer", "", 200); v["active_config_is_published"] != true {
		t.Fatal(v)
	}
}
