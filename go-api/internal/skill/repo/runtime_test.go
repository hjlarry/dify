package repo_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// spec: agent-v2-skills/a-workspace-skill-collides-with-an-attached-skill
// spec: agent-v2-skills/publish-a-new-version-of-an-already-bound-skill
// spec: agent-v2-skills/use-an-earlier-snapshot-after-publishing-different-bindings
// spec: agent-v2-skills/use-draft-bindings-before-publishing
func TestSkillRuntimeBindings(t *testing.T) {
	s, sc, _ := packageStore(t)
	ctx := t.Context()
	agent, current, past := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id) VALUES($1,$2,'Worker','','','roster','roster',$3)`, agent, sc.Tenant, current)
	create := func(name string, release bool) domain.Draft {
		t.Helper()
		d, err := s.Create(ctx, sc, domain.Create{Name: &name, Description: "Description " + name})
		if err != nil {
			t.Fatal(err)
		}
		if release {
			if _, err = s.Publish(ctx, sc, d.ID, domain.VersionEdit{}); err != nil {
				t.Fatal(err)
			}
		}
		return d
	}
	first, second, third := create("alpha", true), create("beta", true), create("gamma", false)
	for snap, id := range map[string]string{current: first.ID, past: second.ID} {
		pgtest.Exec(t, s.Pool, `INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,$4,0)`, sc.Tenant, agent, snap, id)
	}
	if _, err := s.ReplaceBindings(ctx, sc, agent, []string{third.ID, second.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	read := func(snapshot string, draft bool, want ...string) []run.AgentAsset {
		t.Helper()
		out, err := s.RuntimeSkills(ctx, run.SkillSelection{Tenant: sc.Tenant, Agent: agent, Snapshot: snapshot, Draft: draft})
		if err != nil || len(out) != len(want) {
			t.Fatal(out, err)
		}
		for i, name := range want {
			if out[i].Name != name || out[i].ID == "" || *out[i].Media != "application/zip" {
				t.Fatal(out)
			}
		}
		return out
	}
	read(past, true, "alpha", "beta")
	read("", false, "alpha")
	before := read(past, false, "beta")[0]
	pgtest.Exec(t, s.Pool, "UPDATE agents SET active_config_snapshot_id=$2 WHERE id=$1", agent, past)
	if active := read("", false, "beta")[0]; active.ID != before.ID {
		t.Fatal(active)
	}
	if _, err := s.Overwrite(ctx, sc, second.ID, nil, zipData(t, "beta", "Draft only", []byte{0, 1})); err != nil {
		t.Fatal(err)
	}
	if old := read(past, false, "beta")[0]; old.ID != before.ID || old.Description != second.Description {
		t.Fatal(old)
	}
	v, err := s.Publish(ctx, sc, second.ID, domain.VersionEdit{})
	if err != nil {
		t.Fatal(err)
	}
	live := read(past, false, "beta")[0]
	if live.ID == before.ID || live.Description != "Draft only" || live.WorkspaceSkillID != second.ID || *live.Hash != v.Hash {
		t.Fatal(live)
	}
	if active := read("", false, "beta")[0]; active.ID != live.ID || *active.Hash != v.Hash {
		t.Fatal(active)
	}
	sel := run.SkillSelection{Tenant: sc.Tenant, Agent: agent, Draft: true}
	soul := run.AgentSoul{Skills: []run.AgentAsset{{Name: "alpha", ID: "direct"}, {Name: "beta", Missing: true}}}
	if err = soul.LoadSkills(ctx, s, sel, true); err != nil || len(soul.Skills) != 2 {
		t.Fatal(soul.Skills, err)
	}
	if err = soul.LoadSkills(ctx, s, sel, false); err != nil || len(soul.Skills) != 3 || soul.Skills[0].ID != "direct" || soul.Skills[0].Name != "alpha" || soul.Skills[2].ID != live.ID {
		t.Fatal(soul.Skills, err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE tool_files SET tenant_id=$2 WHERE id=$1", live.ID, uuid.NewString())
	read(past, false)
	read("", true, "alpha")
}
