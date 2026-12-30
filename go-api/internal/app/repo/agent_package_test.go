package repo_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentPackageSelection(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	sc, err := s.CreateAgent(ctx, sc, domain.AgentMetadata{Metadata: domain.Metadata{Name: "Export"}})
	if err != nil {
		t.Fatal(err)
	}
	if id, err := s.RosterAgentForApp(ctx, domain.Scope{Tenant: sc.Tenant, App: sc.App}); err != nil || id != sc.Agent {
		t.Fatal(id, err)
	}
	var active string
	if err = s.Pool.QueryRow(ctx, "SELECT active_config_snapshot_id FROM agents WHERE id=$1", sc.Agent).Scan(&active); err != nil {
		t.Fatal(err)
	}
	read := func(version string, binary bool) domain.AgentExportSource {
		t.Helper()
		src, err := s.ReadAgentPackage(ctx, sc, version, binary)
		if err != nil {
			t.Fatal(err)
		}
		if src.App.Name != "Export" || src.App.Mode != "agent" || src.Metadata.Name != "Export" || src.Site["code"] != nil {
			t.Fatal(src)
		}
		return src
	}
	// Baselines can be an implicit fallback but cannot be requested by id.
	base := read("", false)
	if _, err = s.ReadAgentPackage(ctx, sc, active, true); !errors.Is(err, domain.ErrAgentVersion) {
		t.Fatal(err)
	}
	file, tool, other, skill, version := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	run := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	run(`UPDATE agent_config_revisions SET operation='publish_draft' WHERE current_snapshot_id=$1`, active)
	run(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by) VALUES
 ($1,$2,'local','image','a',10,'png',$3),($4,gen_random_uuid(),'local','foreign','b',5,'txt',$3)`, file, sc.Tenant, sc.Account, other)
	run(`UPDATE sites SET icon_type='image',icon=$1 WHERE app_id=$2`, file, sc.App)
	run(`INSERT INTO tool_files(id,tenant_id,user_id,file_key,mimetype,name,size) VALUES($1,$2,$3,'skill','application/zip','s.zip',10)`, tool, sc.Tenant, sc.Account)
	run(`INSERT INTO skills(id,tenant_id,name,display_name,latest_published_version_id) VALUES($1,$2,'current','Current',$3)`, skill, sc.Tenant, version)
	run(`INSERT INTO skill_versions(id,skill_id,version_number,manifest,archive_tool_file_id,hash_code,archive_size)
 VALUES($1,$2,1,'{"name":"published","description":"Previous"}',$3,'h',10)`, version, skill, tool)
	run(`INSERT INTO agent_skill_binding_snapshots(id,tenant_id,agent_id,config_snapshot_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,$4,2)`, sc.Tenant, sc.Agent, active, skill)
	draft := fmt.Sprintf(`{"config_skills":[{"name":"local","file_id":"%s"}],"config_files":[{"name":"x","file_id":"%s","file_kind":"upload_file"}]}`, tool, other)
	run(`INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,config_snapshot)
 VALUES(gen_random_uuid(),$1,$2,'draft','',$3)`, sc.Tenant, sc.Agent, draft)
	y := read("", false)
	if y.Soul != draft || len(y.Uploads)+len(y.ToolFiles) != 0 || len(y.WorkspaceSkills) != 1 || y.WorkspaceSkills[0].Name != "current" || y.WorkspaceSkills[0].Key != "" {
		t.Fatal(y)
	}
	d := read("", true)
	if d.Soul != draft || len(d.WorkspaceSkills) != 0 || len(d.Uploads) != 1 || d.Uploads[file].Key != "image" || d.ToolFiles[tool].Key != "skill" {
		t.Fatal(d)
	}
	if _, err = d.Portable(&domain.AgentAssets{}); err == nil {
		t.Fatal("foreign upload exported")
	}
	v := read(active, true)
	if v.Soul != base.Soul || len(v.ToolFiles) != 0 || len(v.WorkspaceSkills) != 1 || v.WorkspaceSkills[0] != (domain.PackageSkill{Name: "published", Description: "Previous", DisplayName: "Published", Priority: 2, Key: "skill"}) {
		t.Fatal(v)
	}
	run(`INSERT INTO agent_skill_bindings(id,tenant_id,agent_id,skill_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,9)`, sc.Tenant, sc.Agent, skill)
	if read("", false).WorkspaceSkills[0].Priority != 9 || read("", true).WorkspaceSkills[0].Priority != 9 || read(active, true).WorkspaceSkills[0].Priority != 2 {
		t.Fatal("mixed versions")
	}
	run(`UPDATE skill_versions SET manifest='{}' WHERE id=$1`, version)
	if b := read("", true).WorkspaceSkills[0]; !b.Legacy || b.Name != "current" {
		t.Fatal(b)
	}
	for _, bad := range []domain.Scope{{Tenant: uuid.NewString(), App: sc.App, Agent: sc.Agent, Account: sc.Account}, {Tenant: sc.Tenant, App: sc.App, Agent: uuid.NewString(), Account: sc.Account}} {
		if _, err = s.ReadAgentPackage(ctx, bad, active, true); !errors.Is(err, domain.ErrMissing) && !errors.Is(err, domain.ErrAgentMissing) {
			t.Fatal(err)
		}
	}
	run("UPDATE agents SET status='archived' WHERE id=$1", sc.Agent)
	if _, err = s.ReadAgentPackage(ctx, sc, "", true); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}
