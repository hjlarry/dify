package repo_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

const callSoul = `{"model":{"plugin_id":"test","model_provider":"vendor","model":"private-model"},"app_variables":[{"name":"file","type":"file","required":true}],"prompt":{"system_prompt":"private-prompt"}}`

func TestAgentCandidateRelease(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p := testCallParent(t, s)
	target := domain.CallTarget{Kind: "dify", ID: uuid.NewString()}
	version, next, app, skill := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,active_config_snapshot_id,active_config_has_model)
        VALUES($1,$2,'Research','Draft','','roster','agent_app',$3,$4,true)`, target.ID, p.Tenant, app, version)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,summary,config_snapshot)
        VALUES($1,$2,$3,1,'Published',$4),($5,$2,$3,2,'Second',$4)`, version, p.Tenant, target.ID, callSoul, next)
	exec(`INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority)
        VALUES(gen_random_uuid(),$1,$2,$3,$4,2)`, p.Tenant, target.ID, version, skill)
	get := func(parent domain.CallParent, pin string, allowed bool) domain.CallRelease {
		t.Helper()
		r, err := s.CallRelease(t.Context(), parent, target, pin)
		if allowed && err != nil || !allowed && !errors.Is(err, domain.ErrCallUnavailable) {
			t.Fatal(allowed, err)
		}
		return r
	}
	p.Config.Targets = []domain.CallTarget{target}
	get(p, "", false)
	publish := func(v string, n int) {
		exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
        VALUES(gen_random_uuid(),$1,$2,$3,$4,'publish_draft')`, p.Tenant, target.ID, v, n)
	}
	publish(version, 1)
	r := get(p, "", true)
	if r.Snapshot != version || r.Summary != "Published" || r.App != app || len(r.SkillIDs) != 1 || r.SkillIDs[0] != skill || !r.SupportsFiles() {
		t.Fatal("wrong target")
	}
	layer, _ := domain.CallLayer("private-launch", true, []domain.CallRelease{r})
	raw, _ := json.Marshal(layer.Config)
	if strings.Contains(string(raw), "private-model") || strings.Contains(string(raw), "private-prompt") || !strings.Contains(string(raw), "application/octet-stream") {
		t.Fatal("incorrect public card")
	}
	changed := p
	changed.Tenant = uuid.NewString()
	get(changed, "", false)
	changed = p
	changed.Agent = target.ID
	get(changed, "", false)
	changed = p
	changed.Config.Targets = nil
	get(changed, "", false)
	exec(`UPDATE agents SET active_config_snapshot_id=$1 WHERE id=$2`, next, target.ID)
	get(p, "", false)
	get(p, version, true)
	get(p, next, false)
	publish(next, 2)
	if r = get(p, "", true); r.Snapshot != next || len(r.SkillIDs) != 0 {
		t.Fatal("old snapshot leaked")
	}
	get(p, version, true)
	exec(`UPDATE agents SET status='archived' WHERE id=$1`, target.ID)
	get(p, version, false)
}
