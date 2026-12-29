package repo_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenAppsVisibilityBeforePagination(t *testing.T) {
	s, sc := fixture(t)
	db := s.Pool
	older := uuid.NewString()
	pgtest.Exec(t, db, "UPDATE accounts SET status='active' WHERE id=$1", sc.Account)
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name,created_at) VALUES ($1,'Older','2021-01-01')", older)
	pgtest.Exec(t, db, "INSERT INTO tenant_account_joins(account_id,tenant_id,role,current) VALUES($1,$2,'editor',false)", sc.Account, older)
	one, two, own := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,updated_at,maintainer) VALUES
 ($1,$4,'Late','workflow',false,true,'2025-01-05',NULL),
 ($2,$5,'B','chat',false,true,'2023-01-04',NULL),
 ($3,$5,'Own 10%','agent-chat',true,true,'2021-01-02',$6),
 (gen_random_uuid(),$5,'Hidden','chat',true,true,'2026-01-06',NULL),
 (gen_random_uuid(),$4,'API off','workflow',true,false,'2025-01-06',NULL),
 (gen_random_uuid(),$4,'Excluded','completion',false,true,'2025-01-07',NULL)`, one, two, own, sc.Tenant, older, sc.Account)
	f := domain.OpenAppsFilter{Account: sc.Account, AllApps: true, Page: 1, Limit: 2, Workspaces: []domain.OpenWorkspace{{Tenant: sc.Tenant, All: true}, {Tenant: older, Allowed: []string{two}}}}
	check := func(total int, ids ...string) {
		t.Helper()
		rows, n, err := s.OpenApps(t.Context(), f)
		if err != nil || n != total || len(rows) != len(ids) {
			t.Fatal(rows, n, err)
		}
		for i, id := range ids {
			if rows[i].ID != id || rows[i].WorkspaceName == "" {
				t.Fatal(rows)
			}
		}
	}
	check(3, two, own)
	f.Page = 2
	check(3, one)
	f.Page = math.MaxInt
	check(3)
	f.Page = 1
	f.Mode = "chat"
	check(1, two)
	f.ExactID = one
	check(1, one)
	f.Mode, f.ExactID, f.Search = "", "", "%"
	check(1, own)
	f.Search, f.AllApps = " ", false
	check(0)
	f.Search = ""
	f.Bound = []string{two}
	check(1, two)
	pgtest.Exec(t, db, "DELETE FROM tenant_account_joins WHERE account_id=$1 AND tenant_id=$2", sc.Account, older)
	check(0)
	f.Account = ""
	check(1, two)
	pgtest.Exec(t, db, "UPDATE tenants SET status='archive' WHERE id=$1", older)
	check(0)
}

func TestOpenSettingsPublishVisibility(t *testing.T) {
	s, sc := fixture(t)
	db := s.Pool
	sc.App = uuid.NewString()
	agent, snap := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,api_rpm,api_rph)
        VALUES($1,$2,'Example','agent',true,true,4,22)`, sc.App, sc.Tenant)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,app_id,scope,source,role,active_config_snapshot_id)
        VALUES($1,$2,'Example','',$3,'roster','agent_app','helper',$4)`, agent, sc.Tenant, sc.App, snap)
	check := func(ready bool) {
		t.Helper()
		r, err := s.OpenSettings(t.Context(), sc, "agent")
		if err != nil || r.Ready != ready || !r.APIEnabled || !r.SiteEnabled || r.RPM != 4 || r.RPH != 22 || r.Info["role"] != "helper" ||
			r.Site["access_token"] != nil || r.Site["use_icon_as_answer_icon"] != false || r.Site["show_workflow_steps"] != nil {
			t.Fatal(r, err)
		}
	}
	check(false)
	enabled := true
	change := domain.SettingsChange{Mode: "agent", AgentID: agent, APIEnabled: &enabled}
	if _, err := s.WriteSettings(t.Context(), sc, change); !errors.Is(err, domain.ErrAgentNotPublished) {
		t.Fatal("draft admission", err)
	}
	pgtest.Exec(t, db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
        VALUES(gen_random_uuid(),$1,$2,$3,1,'publish_draft')`, sc.Tenant, agent, uuid.NewString())
	check(false)
	pgtest.Exec(t, db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
        VALUES(gen_random_uuid(),$1,$2,$3,2,'save_new_version')`, sc.Tenant, agent, snap)
	check(true)
	change.AgentID = uuid.NewString()
	if _, err := s.WriteSettings(t.Context(), sc, change); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("binding changed", err)
	}
	change.AgentID = agent
	enabled = false
	if result, err := s.WriteSettings(t.Context(), sc, change); err != nil || result.APIEnabled || !result.SiteEnabled {
		t.Fatal(result, err)
	}
	var stamp time.Time
	if err := db.QueryRow(t.Context(), "SELECT updated_at FROM apps WHERE id=$1 AND updated_by=$2 AND NOT enable_api", sc.App, sc.Account).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteSettings(t.Context(), sc, change); err != nil {
		t.Fatal(err)
	}
	var after time.Time
	if err := db.QueryRow(t.Context(), "SELECT updated_at FROM apps WHERE id=$1", sc.App).Scan(&after); err != nil || !after.Equal(stamp) {
		t.Fatal(stamp, after, err)
	}
	enabled = true
	if result, err := s.WriteSettings(t.Context(), sc, change); err != nil || !result.APIEnabled {
		t.Fatal(result, err)
	}
	if _, err := s.OpenSettings(t.Context(), sc, "workflow"); err == nil {
		t.Fatal("mode not checked")
	}
	sc.Tenant = uuid.NewString()
	if _, err := s.OpenSettings(t.Context(), sc, "agent"); err == nil {
		t.Fatal("workspace not checked")
	}
}

func TestOpenSettingsAgentMetadata(t *testing.T) {
	s, sc := fixture(t)
	sc.App = uuid.NewString()
	agent := uuid.NewString()
	db := s.Pool
	ctx := t.Context()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,icon_type,icon,icon_background)
        VALUES($1,$2,'Former','agent',true,true,'emoji','🐳','#eee')`, sc.App, sc.Tenant)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,app_id,scope,source,role,icon_background)
        VALUES($1,$2,'Former','',$3,'roster','agent_app','role','#eee'),
            (gen_random_uuid(),$2,'Taken','',NULL,'roster','roster','','')`, agent, sc.Tenant, sc.App)
	name, icon, role, kind := "Taken", "https://example.org/icon", "", "link"
	c := domain.SettingsChange{Mode: "agent", AgentID: agent, Info: &domain.Patch{Name: &name, Icon: &icon, IconType: &kind}, Role: &role}
	if _, err := s.WriteSettings(ctx, sc, c); !errors.Is(err, domain.ErrAgentNameConflict) {
		t.Fatal(err)
	}
	r, err := s.OpenSettings(ctx, sc, "agent")
	if err != nil || r.Info["name"] != "Former" || r.Info["icon"] != "🐳" || r.Info["role"] != "role" {
		t.Fatal(r, err)
	}
	name = "New"
	kind = "image"
	icon = uuid.NewString()
	if _, err := s.WriteSettings(ctx, sc, c); !errors.Is(err, domain.ErrIcon) {
		t.Fatal("accepted unowned image", err)
	}
	kind, icon = "link", "https://example.org/icon"
	r, err = s.WriteSettings(ctx, sc, c)
	if err != nil || r.Info["name"] != name || r.Info["icon_background"] != "#eee" || r.Info["role"] != "" {
		t.Fatal(r, err)
	}
	var synced bool
	if err := db.QueryRow(ctx, `SELECT name=$1 AND icon_type='link' AND icon=$2 AND role='' AND icon_background='#eee'
        AND updated_by=$3 FROM agents WHERE id=$4`, name, icon, sc.Account, agent).Scan(&synced); err != nil || !synced {
		t.Fatal("agent identity", synced, err)
	}
	next := "#fff"
	c.Info = &domain.Patch{IconBackground: &next}
	r, err = s.WriteSettings(ctx, sc, c)
	if err != nil || r.Info["icon"] != icon || r.Info["icon_background"] != next {
		t.Fatal(r, err)
	}
}

func TestOpenSettingsSiteChanges(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	sc.App = uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'A','chat',true,true)`, sc.App, sc.Tenant)
	title := "New"
	off, on := false, true
	c := domain.SettingsChange{Mode: "chat", Site: &domain.SitePatch{Title: &title, Inverted: &on}, SiteEnabled: &off}
	if _, err := s.WriteSettings(ctx, sc, c); !errors.Is(err, domain.ErrMissingSite) {
		t.Fatal(err)
	}
	if r, err := s.OpenSettings(ctx, sc, c.Mode); err != nil || !r.SiteEnabled {
		t.Fatal("partial update", r, err)
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO sites(app_id,title,default_language,code,custom_disclaimer,customize_token_strategy)
        VALUES($1,'Before','en-US','before','','not_allow')`, sc.App)
	image, foreign := "image", uuid.NewString()
	c.Site.IconType, c.Site.Icon = &image, &foreign
	if _, err := s.WriteSettings(ctx, sc, c); !errors.Is(err, domain.ErrIcon) {
		t.Fatal("accepted unknown upload", err)
	}
	c.Site.IconType, c.Site.Icon = nil, nil
	r, err := s.WriteSettings(ctx, sc, c)
	if err != nil || r.SiteEnabled || !r.APIEnabled || r.Site["chat_color_theme_inverted"] != true || r.Site["access_token"] != "before" ||
		r.SiteResult["title"] != "New" || r.SiteResult["app_id"] != sc.App || r.SiteResult["access_token"] != "before" || len(r.SiteResult) != 17 {
		t.Fatal(r, err)
	}
	c = domain.SettingsChange{Mode: "chat", RotateSite: true}
	r, err = s.WriteSettings(ctx, sc, c)
	if err != nil {
		t.Fatal(err)
	}
	code := r.Site["access_token"].(string)
	if len(code) != 16 || code != r.SiteResult["code"] || code != r.SiteResult["access_token"] || r.Site["title"] != "New" {
		t.Fatal(r)
	}
	r, err = s.WriteSettings(ctx, sc, c)
	if err != nil || r.Site["access_token"] == code {
		t.Fatal(r, err)
	}
	sc.Tenant = uuid.NewString()
	if _, err = s.WriteSettings(ctx, sc, c); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}
