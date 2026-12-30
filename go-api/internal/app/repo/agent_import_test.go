package repo_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentImportTransaction(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	id, file, foreign := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO skills(id,tenant_id,name,display_name)
 VALUES($1,$2,'real','Local'),(gen_random_uuid(),gen_random_uuid(),'real','Elsewhere'),(gen_random_uuid(),gen_random_uuid(),'absent','Not ours')`, id, sc.Tenant)
	exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by)
 VALUES($1,$2,'local','ours','a',10,'txt',$3),($4,gen_random_uuid(),'local','foreign','b',5,'txt',$3)`, file, sc.Tenant, sc.Account, foreign)
	prepare := func(binary bool) domain.AgentImport {
		t.Helper()
		src := fmt.Sprintf(`{"config_files":[{"name":"a","file_id":"%s","file_kind":"upload_file"},{"name":"b","file_id":"%s","file_kind":"upload_file"}]}`, file, foreign)
		soul, err := domain.PortableAgentSoul(src)
		if err != nil {
			t.Fatal(err)
		}
		p := domain.AgentPackage{Schema: 1, Metadata: map[string]any{"name": "Ada", "role": "Writer", "description": "notes", "icon_type": "emoji", "icon": "ℹ"}, Soul: soul}
		if !binary {
			p.WorkspaceSkills = []domain.PackageSkill{{Name: "real", Priority: 5}, {Name: "missing", Priority: 7}, {Name: "absent", Priority: 1}}
		}
		doc := domain.AgentDocument{Version: "0.7.0", Kind: "app", App: map[string]any{"mode": "agent", "name": "Ada", "icon_type": "emoji", "icon": "🐱"}, Site: map[string]any{"title": "Demo"}, Agent: domain.AgentPackageReference{PackageRef: "a"}, Packages: map[string]domain.AgentPackage{"a": p}}
		in, err := doc.PrepareImport(domain.ImportOptions{}, binary)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	checkUse := func(used bool) {
		t.Helper()
		var n int
		if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM upload_files WHERE (id=$1 AND used=$2) OR (id=$3 AND NOT used)`, file, used, foreign).Scan(&n); err != nil || n != 2 {
			t.Fatal(err, n)
		}
	}
	exec("ALTER TABLE agent_skill_binding_snapshots ADD CONSTRAINT reject_priority CHECK (priority<>5)")
	if got, _, err := s.ImportAgent(ctx, sc, prepare(false)); err == nil || got.App != "" || !strings.Contains(err.Error(), "reject_priority") {
		t.Fatal(got, err)
	}
	checkUse(false)
	for _, table := range []string{"apps", "agents", "sites", "app_model_configs", "agent_config_drafts", "agent_config_snapshots", "agent_config_revisions", "agent_skill_bindings"} {
		var n int
		if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
	exec("ALTER TABLE agent_skill_binding_snapshots DROP CONSTRAINT reject_priority")
	created, warnings, err := s.ImportAgent(ctx, sc, prepare(false))
	if err != nil || len(warnings) != 3 || warnings[0]["code"] != "agent_file_missing" || warnings[1]["details"].(domain.View)["name"] != "absent" || warnings[2]["details"].(domain.View)["name"] != "missing" {
		t.Fatal(created, warnings, err)
	}
	checkUse(true)
	var active string
	err = s.Pool.QueryRow(ctx, `SELECT v.id::text FROM agents g JOIN apps a ON a.id=g.app_id JOIN sites s ON s.app_id=g.app_id
 JOIN agent_config_drafts d ON d.agent_id=g.id AND d.draft_type='draft' AND d.draft_owner_key=''
 JOIN agent_config_snapshots v ON v.agent_id=g.id AND v.id=g.active_config_snapshot_id AND v.id=d.base_snapshot_id AND d.config_snapshot=v.config_snapshot
 JOIN agent_config_revisions r ON r.agent_id=g.id AND r.current_snapshot_id=v.id AND r.operation='import_package'
 JOIN agent_skill_bindings b ON b.agent_id=g.id AND b.skill_id=$3 AND b.priority=5
 JOIN agent_skill_binding_snapshots x ON x.agent_id=g.id AND x.skill_id=b.skill_id AND x.priority=b.priority AND x.config_snapshot_id=v.id
 WHERE g.id=$1 AND a.id=$2 AND g.tenant_id=$4 AND g.source='imported' AND g.role='Writer' AND g.icon='🐱' AND s.title='Demo'
 AND NOT g.active_config_is_published AND NOT a.enable_site AND NOT a.enable_api AND a.app_model_config_id IS NOT NULL`, created.Agent, created.App, id, sc.Tenant).Scan(&active)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := s.ReadAgentPackage(ctx, created, active, false)
	if err != nil || len(selected.WorkspaceSkills) != 1 || !strings.Contains(selected.Soul, file) || strings.Contains(selected.Soul, foreign) {
		t.Fatal(selected, err)
	}
	for _, binary := range []bool{false, true} {
		next, _, err := s.ImportAgent(ctx, sc, prepare(binary))
		if err != nil {
			t.Fatal(err)
		}
		copy, err := s.ReadAgentPackage(ctx, next, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if !binary && (copy.App.Name != "Ada" || copy.Metadata.Name != "Ada import") {
			t.Fatal(copy)
		}
		if binary && (copy.App.Name != "Ada import 2" || copy.Metadata.Name != copy.App.Name || *copy.Metadata.Icon != "ℹ" || *copy.App.Icon != "🐱" || len(copy.WorkspaceSkills) > 0) {
			t.Fatal(copy)
		}
	}
}
