package app_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/google/uuid"

	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSharedSiteBootstrap(t *testing.T) {
	t.Setenv("FILES_URL", "")
	h := shareHost(t, `{"nodes":[],"edges":[]}`)
	db := h.Storage.PG
	raw, header := h.request("GET", "/api/site", "", nil, false, 200)
	if header.Get("Cache-Control") != "" || bytes.Contains(raw, []byte("tenant_id")) || bytes.Contains(raw, []byte("customize_token_strategy")) {
		t.Fatal(header, string(raw))
	}
	view := func() obj { return h.web("GET", "site", nil, 200) }
	site := view()
	if len(site) != 9 || site["app_id"] != h.app || site["mode"] != "workflow" || site["model_config"] != nil || site["enable_site"] != true || site["end_user_id"] == nil || site["plan"] != "basic" || site["site"].(obj)["custom_disclaimer"] != "notice" {
		t.Fatal(site)
	}
	pgtest.Exec(t, db, "UPDATE sites SET icon_type='image',icon=$1,copyright='private',input_placeholder='test' WHERE app_id=$2", uuid.NewString(), h.app)
	if d := view()["site"].(obj); d["icon"] != "🤖" || d["icon_url"] != nil || d["icon_type"] != "emoji" || d["copyright"] != "private" {
		t.Fatal(d)
	}
	h.Auth.Config.Edition = "CLOUD"
	if d := view()["site"].(obj); d["copyright"] != nil || d["input_placeholder"] != nil {
		t.Fatal(d)
	}
	h.Auth.Config.Edition = "COMMUNITY"
	h.Auth.Config.ReplaceLogo = true
	scope := files.Scope{Tenant: h.Tenant, Account: h.Account}
	logo, err := h.w.Knowledge.Files.Save(t.Context(), scope, files.FileInput{Name: "site.svg", Media: "image/svg+xml", Data: []byte("<svg/>")}, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE sites SET icon=$1 WHERE app_id=$2", logo.ID, h.app)
	pgtest.Exec(t, db, `UPDATE tenants SET custom_config=json_build_object('remove_webapp_brand',true,'replace_webapp_logo',$1::text,'private','never disclose')::text WHERE id=$2`, logo.ID, h.Tenant)
	doc := view()
	custom := doc["custom_config"].(obj)
	if len(custom) != 2 || custom["remove_webapp_brand"] != true || doc["can_replace_logo"] != true {
		t.Fatal(doc)
	}
	for _, url := range []string{doc["site"].(obj)["icon_url"].(string), custom["replace_webapp_logo"].(string)} {
		if !strings.HasPrefix(url, "/files/") {
			t.Fatal(url)
		}
		if content, headers := h.request("GET", url, "", nil, false, 200); string(content) != "<svg/>" || headers.Get("Content-Disposition") != "inline" {
			t.Fatal(headers, string(content))
		}
	}
	pgtest.Exec(t, db, "UPDATE upload_files SET tenant_id=gen_random_uuid() WHERE id=$1", logo.ID)
	h.request("GET", custom["replace_webapp_logo"].(string), "", nil, false, 404)
	if d := view()["site"].(obj); d["icon"] != "🤖" || d["icon_url"] != nil {
		t.Fatal(d)
	}
	config := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO app_model_configs(id,app_id,pre_prompt,agent_mode) VALUES($1,$2,'never disclose','{"enabled":true,"strategy":"react"}')`, config, h.app)
	pgtest.Exec(t, db, "UPDATE apps SET mode='chat',app_model_config_id=$1,workflow_id=NULL WHERE id=$2", config, h.app)
	if d := view(); d["mode"] != "agent-chat" || d["model_config"] != nil {
		t.Fatal(d)
	}
	var mode string
	if err := db.QueryRow(t.Context(), "SELECT mode FROM apps WHERE id=$1", h.app).Scan(&mode); err != nil || mode != "agent-chat" {
		t.Fatal(mode, err)
	}
	pgtest.Exec(t, db, "UPDATE tenants SET status='archive' WHERE id=$1", h.Tenant)
	if d := h.web("GET", "site", nil, 404); d["code"] != "app_not_found" {
		t.Fatal(d)
	}
}
