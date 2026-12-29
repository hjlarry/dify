package transport_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
	"github.com/langgenius/dify/go-api/internal/skill/repo"
	"github.com/langgenius/dify/go-api/internal/skill/transport"
)

type object = map[string]any

const skills = "workspaces/current/skills"

func setup(t *testing.T) *consoletest.Console {
	t.Helper()
	c := consoletest.New(t, config.Config{})
	s := &repo.Store{Pool: c.Storage.PG, Objects: blob.Local{Root: t.TempDir()}, Limits: domain.Limits{Entries: 5000, Bytes: 8 << 20, Archive: 4 << 20}}
	a := transport.API{Auth: c.Auth, Required: c.Required, Store: s, Uploads: knowledge.UploadLimits{File: 1, Image: 1, Audio: 1, Video: 1}}
	a.Register(c.Mux)
	a.RegisterInner(c.Mux, "test-runtime")
	c.Start()
	c.Login()
	return c
}

type skillView struct{ commercial.CommunityPorts }

func (skillView) CheckAccess(_ context.Context, _, _, scene, kind, id string) (bool, error) {
	return scene == "skill_view" && kind == "" && id == "", nil
}

func TestSkillConsole(t *testing.T) {
	c := setup(t)
	empty := c.JSON("POST", skills, object{}, 201)
	if empty["display_name"] != domain.Untitled || empty["files"].([]any)[0].(object)["content"] != domain.EmptyDraft {
		t.Fatal(empty)
	}
	for _, in := range []object{{"name": "not_valid"}, {"tags": nil}, {"name": "ok", "extra": true}} {
		if out := c.JSON("POST", skills, in, 400); out["code"] != "invalid_request" {
			t.Fatal(out)
		}
	}
	in := object{"name": "pricing-guide", "tags": []string{"Sales", "Demo"}, "description": "Check price"}
	item := c.JSON("POST", skills, in, 201)
	if out := c.JSON("POST", skills, in, 400); out["code"] != "skill_name_conflict" {
		t.Fatal(out)
	}
	path := skills + "/" + item["id"].(string)
	if out := c.JSON("GET", skills+"?keyword=price&tag=Sales&tag=demo", nil, 200); out["total"] != float64(1) {
		t.Fatal(out)
	}
	c.JSON("GET", skills+"?limit=0", nil, 422)
	c.JSON("GET", skills+"/"+uuid.NewString(), nil, 404)
	if out := c.JSON("GET", skills+"/tags", nil, 200); len(out["data"].([]any)) != 2 {
		t.Fatal(out)
	}
	if stale := c.JSON("PATCH", path, object{"expected_updated_at": 1}, 409); stale["code"] != "skill_conflict" || stale["details"].(object)["current_updated_at"] != item["updated_at"] {
		t.Fatal(stale)
	}
	c.JSON("PATCH", path, object{"display_name": "报价单", "expected_updated_at": item["updated_at"]}, 200)
	if out := c.JSON("GET", path, nil, 200); out["display_name"] != "报价单" || out["created_by"] != c.Account {
		t.Fatal(out)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", c.Tenant, c.Account)
	c.JSON("GET", path, nil, 200)
	c.JSON("PATCH", path, object{"display_name": "x"}, 403)
	c.Auth.Config.RBACEnabled = true
	c.Auth.Enterprise = skillView{}
	c.JSON("GET", path, nil, 200)
	c.JSON("POST", skills, object{}, 403)
}

func TestSkillCopyAndDelete(t *testing.T) {
	c := setup(t)
	pg := c.Storage.PG
	d := c.JSON("POST", skills, object{"name": "letter", "display_name": "信件", "tags": []string{"Customer"}}, 201)
	id := d["id"].(string)
	endpoint := skills + "/" + id
	b := postFile(t, c, skills+"/files/upload", "a.md", []byte("Example"), 201)
	c.JSON("PATCH", endpoint+"/files", object{"operation": "upsert_tool_file", "path": "a.md", "tool_file_id": b["id"]}, 200)
	c.JSON("POST", endpoint+"/publish", object{}, 200)
	pgtest.Exec(t, pg, "INSERT INTO agent_skill_bindings(id,tenant_id,skill_id,agent_id,priority) VALUES(gen_random_uuid(),$1,$2,$3,0)", c.Tenant, id, uuid.NewString())
	for _, suffix := range []string{"-copy", "-copy-2"} {
		dup := c.JSON("POST", endpoint+"/duplicate", nil, 201)
		if dup["name"] != "letter"+suffix || dup["display_name"] != "信件 (copy)" || dup["tags"].([]any)[0] != "Customer" || dup["latest_published_version_id"] != nil || dup["reference_count"] != float64(0) {
			t.Fatal(dup)
		}
		copyPath := skills + "/" + dup["id"].(string)
		if suffix == "-copy" {
			c.JSON("POST", copyPath+"/publish", nil, 200)
		} else {
			c.JSON("DELETE", copyPath, nil, 200)
		}
	}
	for _, in := range []object{nil, {"confirmation_name": "letter"}} {
		r := c.JSON("DELETE", endpoint, in, 409)
		if r["code"] != "skill_delete_confirmation_required" {
			t.Fatal(r)
		}
	}
	copyID := c.JSON("GET", skills+"?keyword=letter-copy", nil, 200)["data"].([]any)[0].(object)["id"].(string)
	c.JSON("DELETE", endpoint, object{"confirmation_name": "信件"}, 200)
	c.JSON("GET", endpoint, nil, 404)
	if r := c.JSON("GET", skills+"/"+copyID+"/files/preview?path=a.md", nil, 200); r["content"] != "Example" {
		t.Fatal(r)
	}
	var found bool
	if err := pg.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM skill_draft_files WHERE skill_id=$1
  UNION ALL SELECT FROM skill_versions WHERE skill_id=$1
  UNION ALL SELECT FROM agent_skill_bindings WHERE skill_id=$1
  UNION ALL SELECT FROM tag_bindings WHERE target_id=$1)`, id).Scan(&found); err != nil || found {
		t.Fatal(found, err)
	}
}
