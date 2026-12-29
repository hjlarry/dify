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
