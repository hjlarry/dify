package provider_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

type installationPolicy struct {
	commercial.EnterprisePort
	rule atomic.Value
}

func (p *installationPolicy) SystemInfo(context.Context) (map[string]any, error) {
	return obj{"PluginInstallationPermission": p.rule.Load()}, nil
}

type pluginPlan struct {
	commercial.SaaSPort
	plan  atomic.Value
	calls atomic.Int32
}

func (p *pluginPlan) Plans(_ context.Context, ids []string) (map[string]string, error) {
	p.calls.Add(1)
	plan := p.plan.Load().(string)
	if plan == "error" {
		return nil, errors.New("billing offline")
	}
	return map[string]string{ids[0]: plan}, nil
}

func TestPluginInstallation(t *testing.T) {
	const base = ws + "plugin/"
	const id = "langgenius/demo:1.1.0@0123456789abcdef0123456789abcdef"
	const other = "example/example:0.0.1@0123456789abcdef0123456789abcdef"
	const task = "f7210a8c-c4ee-4583-a73f-2e36af74ff00"
	var installs atomic.Int32
	var wrong atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/list", "management/model/list":
			if c.Query.Get("page_size") != "256" || c.Query.Get("response_type") != "paged" {
				t.Error(c.Query)
			}
			if c.Path == "management/model/list" && strings.Join(c.Query["tags"], ",") != "a,b" {
				t.Error(c.Query)
			}
			mock.Reply(w, obj{"list": []obj{{"plugin_id": "langgenius/demo", "tenant_id": c.Tenant}}, "total": 1, "has_more": false})
		case "management/installation/ids":
			mock.Reply(w, obj{"plugin_ids": []string{"langgenius/demo"}})
		case "management/installation/fetch/batch":
			mock.Reply(w, []obj{
				{"plugin_id": "langgenius/demo", "declaration": obj{"model": obj{"provider": "demo"}, "created_at": "2025-11-21T00:00:00.29298939-04:00"}},
				{"plugin_id": "langgenius/tools", "declaration": obj{"tool": obj{"name": "tools"}, "model": obj{"provider": "ignored"}}},
				{"plugin_id": "langgenius/agent", "declaration": obj{"tool": obj{}, "agent_strategy": obj{"name": "agent"}}},
				{"plugin_id": "langgenius/trigger", "declaration": obj{"trigger": obj{"name": "trigger"}}},
				{"plugin_id": "langgenius/source", "declaration": obj{"datasource": obj{"name": "data"}}},
			})
		case "management/install/upload/package":
			file, header, err := r.FormFile("dify_pkg")
			if err != nil {
				t.Error(err)
				http.Error(w, "file", 400)
				return
			}
			defer func() { _ = file.Close() }()
			data, _ := io.ReadAll(file)
			if header.Filename != "dify_pkg" || string(data) != "fixture" || r.FormValue("verify_signature") != "false" {
				t.Error("package request")
			}
			mock.Reply(w, obj{"unique_identifier": id, "manifest": obj{"name": "demo"}})
		case "management/fetch/manifest":
			mock.Reply(w, obj{"name": "demo"})
		case "management/decode/from_identifier":
			key := c.Query.Get("plugin_unique_identifier")
			category := "langgenius"
			if key == other {
				category = "community"
			}
			if wrong.Load() {
				key = other
			}
			mock.Reply(w, obj{"unique_identifier": key, "manifest": obj{"name": "demo"}, "verification": obj{"authorized_category": category}})
		case "management/install/identifiers":
			installs.Add(1)
			if c.Method != "POST" || len(c.Body["metas"].([]any)) != 1 || c.Body["plugin_unique_identifiers"].([]any)[0] != id {
				t.Error(c.Body)
			}
			if c.Body["source"] == "github" && c.Body["metas"].([]any)[0].(obj)["repo"] != "demo/official" {
				t.Error("release meta")
			}
			mock.Reply(w, obj{"task_id": task, "all_installed": false})
		case "management/install/tasks":
			mock.Reply(w, []obj{{"id": task}})
		case "management/install/tasks/" + task:
			mock.Reply(w, obj{"id": task})
		case "management/install/tasks/" + task + "/delete/" + id:
			mock.Reply(w, true)
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	policy := &installationPolicy{EnterprisePort: c.Auth.Enterprise}
	set := func(scope string, market bool) {
		policy.rule.Store(obj{"pluginInstallationScope": scope, "restrictToMarketplaceOnly": market})
	}
	set("all", false)
	c.Auth.Enterprise = policy
	c.Auth.Config.Marketplace = true
	c.Auth.Config.PluginMaxPackageSize = 8
	body := obj{"plugin_unique_identifiers": []string{id}}
	c.JSON("POST", base+"install/pkg", body, 401)
	c.Login()
	defaults := c.JSON("GET", base+"permission/fetch", nil, 200)
	if defaults["install_permission"] != "admins" || defaults["debug_permission"] != "everyone" {
		t.Fatal(defaults)
	}
	change := func(role string, code int) {
		c.JSON("POST", base+"permission/change", obj{"install_permission": role, "debug_permission": "noone"}, code)
	}
	change("invalid", 400)
	change("noone", 200)
	c.JSON("POST", base+"install/pkg", body, 403)
	change("admins", 200)
	c.JSON("GET", base+"list?page_size=257", nil, 400)
	c.JSON("POST", base+"install/pkg", obj{"plugin_unique_identifiers": []string{id, "invalid"}}, 400)
	c.JSON("POST", base+"upload/github", obj{"repo": "demo/../demo", "version": "tag", "package": "demo"}, 400)
	if len(d.Calls()) != 0 {
		t.Fatal("invalid or unauthorized operation reached daemon")
	}
	if c.JSON("GET", base+"list", nil, 200)["total"] != float64(1) {
		t.Fatal("pagination")
	}
	c.JSON("GET", base+"model/list?tags=a&tags=b", nil, 200)
	c.JSON("GET", base+"installed-ids?category=model", nil, 200)
	ids := []string{"langgenius/demo", "langgenius/tools", "langgenius/agent", "langgenius/trigger", "langgenius/source"}
	installed := c.JSON("POST", base+"list/installations/ids", obj{"plugin_ids": ids}, 200)["plugins"].([]any)
	if got := installed[0].(obj)["declaration"].(obj)["created_at"]; got != "2025-11-21T04:00:00.29298939Z" {
		t.Errorf("plugin declaration created_at = %v, want the same instant in UTC", got)
	}
	for i, want := range []string{"model", "tool", "agent-strategy", "trigger", "datasource"} {
		if got := installed[i].(obj)["declaration"].(obj)["category"]; got != want {
			t.Errorf("%s category = %v, want %s", ids[i], got, want)
		}
	}
	upload := func(data string, want int) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		part, err := w.CreateFormFile("pkg", "demo.difypkg")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(part, data)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		c.Do("POST", "/console/api/"+base+"upload/pkg", w.FormDataContentType(), &buf, want)
	}
	upload("too-long!", 400)
	upload("fixture", 200)
	c.JSON("POST", base+"install/pkg", body, 200)
	c.JSON("POST", base+"install/github", obj{"plugin_unique_identifier": id, "repo": "demo/official", "version": "v1", "package": "demo.difypkg"}, 200)
	set("official_only", true)
	before := len(d.Calls())
	upload("fixture", 403)
	c.JSON("POST", base+"install/pkg", body, 403)
	if len(d.Calls()) != before {
		t.Fatal("marketplace-only restriction not applied")
	}
	manifest := func(identifier string, status int) obj {
		return c.JSON("GET", base+"marketplace/pkg?plugin_unique_identifier="+identifier, nil, status)
	}
	if got := manifest(id, 200)["manifest"].(obj); got["name"] != "demo" || got["category"] != "extension" {
		t.Fatal(got)
	}
	manifest(other, 403)
	c.JSON("POST", base+"install/marketplace", obj{"plugin_unique_identifiers": []string{id, other}}, 403)
	wrong.Store(true)
	manifest(id, 502)
	c.JSON("POST", base+"install/marketplace", body, 502)
	wrong.Store(false)
	if installs.Load() != 2 {
		t.Fatal("partially installed a denied batch")
	}
	if c.JSON("POST", base+"install/marketplace", body, 200)["task_id"] != task {
		t.Fatal("installation task")
	}
	c.JSON("GET", base+"tasks", nil, 200)
	c.JSON("GET", base+"tasks/"+task, nil, 200)
	c.JSON("POST", base+"tasks/"+task+"/delete/"+id, nil, 200)
	set("none", false)
	manifest(id, 403)
	c.JSON("POST", base+"install/marketplace", body, 403)
	set("all", false)
	change("everyone", 200)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	change("admins", 403)
	c.JSON("POST", base+"install/pkg", body, 200)
	for _, call := range d.Calls() {
		if call.Tenant != c.Tenant {
			t.Fatal("wrong tenant")
		}
	}
	plan := &pluginPlan{SaaSPort: c.Auth.SaaS}
	plan.plan.Store("sandbox")
	c.Auth.Config.Edition = "CLOUD"
	c.Auth.SaaS = plan
	// The token issuer includes the deployment edition.
	c.JSON("POST", "login", obj{"email": "demo@example.test", "password": base64.StdEncoding.EncodeToString([]byte("Pass123456!"))}, 200)
	before = len(d.Calls())
	if got := c.JSON("POST", base+"upload/pkg", nil, 403); got["code"] != "paid_plan_required" {
		t.Fatal(got)
	}
	plan.plan.Store("error")
	c.JSON("POST", base+"install/pkg", body, 503)
	if len(d.Calls()) != before {
		t.Fatal("cloud entitlement failure reached plugin daemon")
	}
	plan.plan.Store("team")
	c.JSON("POST", base+"install/pkg", body, 200)
	c.JSON("GET", base+"tasks/"+uuid.NewString()+"-bad", nil, 400)
}

type retentionProbe struct {
	commercial.EnterprisePort
	called             atomic.Int32
	tenant, identifier string
}

func (p *retentionProbe) RetainPluginVersion(_ context.Context, tenant, identifier string) error {
	if tenant == p.tenant && identifier == p.identifier {
		p.called.Add(1)
	}
	return errors.New("manager unavailable")
}

func TestPluginUpgradeRetention(t *testing.T) {
	const old = "vendor/demo:1.0.0@0123456789abcdef0123456789abcdef"
	const next = "vendor/demo:2.0.0@0123456789abcdef0123456789abcdef"
	probe := &retentionProbe{identifier: old}
	var refused atomic.Bool
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/fetch/manifest":
			mock.Reply(w, obj{"name": "demo"})
		case "management/decode/from_identifier":
			mock.Reply(w, obj{"unique_identifier": next, "manifest": obj{"name": "demo"}})
		case "management/install/upgrade":
			if probe.called.Load() == 0 || c.Body["original_plugin_unique_identifier"] != old || c.Body["new_plugin_unique_identifier"] != next {
				t.Error("upgrade before retention", c.Body)
			}
			if refused.Load() {
				w.WriteHeader(500)
				return
			}
			mock.Reply(w, obj{"all_installed": true, "task_id": ""})
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, daemon)
	c.Auth.Config.Edition = "ENTERPRISE"
	c.Login()
	probe.tenant, probe.EnterprisePort = c.Tenant, c.Auth.Enterprise
	c.Auth.Enterprise = probe
	c.Auth.Config.Marketplace = true
	generation := "plugin_model_providers_generation:tenant_id:" + c.Tenant
	catalog := "plugin_model_providers:tenant_id:" + c.Tenant
	cache := c.Storage.Redis
	ctx := t.Context()
	if err := cache.Set(ctx, catalog, "outdated", 0).Err(); err != nil {
		t.Fatal(err)
	}
	path := ws + "plugin/upgrade/marketplace"
	body := obj{"original_plugin_unique_identifier": old, "new_plugin_unique_identifier": next}
	refused.Store(true)
	c.JSON("POST", path, body, 502)
	if cache.Exists(ctx, generation).Val() != 0 || cache.Exists(ctx, catalog).Val() != 1 || probe.called.Load() != 1 {
		t.Fatal("refused upgrade changed catalog or missed retention")
	}
	refused.Store(false)
	c.JSON("POST", path, body, 200)
	if cache.Get(ctx, generation).Val() != "1" || cache.Exists(ctx, catalog).Val() != 0 || probe.called.Load() != 2 {
		t.Fatal("successful upgrade did not invalidate catalog or missed retention")
	}
}

func TestPluginDebuggingAndReadme(t *testing.T) {
	const base = ws + "plugin/"
	var issued atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "debugging/key":
			issued.Add(1)
			if c.Method != "POST" {
				t.Error(c.Method)
			}
			mock.Reply(w, obj{"key": "test-key", "private": "discard"})
		case "management/fetch/readme":
			if c.Method != "GET" || c.Query.Get("tenant_id") != c.Tenant || c.Query.Get("plugin_unique_identifier") != mock.Identifier {
				t.Error(c.Query)
			}
			switch c.Query.Get("language") {
			case "zh-Hans":
				mock.Reply(w, obj{"content": "说明"})
			case "en-US":
				mock.Reply(w, obj{"content": "README"})
			case "ja-JP":
				http.NotFound(w, r)
			default:
				t.Error(c.Query)
			}
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, daemon)
	c.Auth.Config.PluginRemoteHost = "plugins.test"
	c.Auth.Config.PluginRemotePort = 5999
	c.Login()
	change := func(permission string) {
		c.JSON("POST", base+"permission/change", obj{"install_permission": "noone", "debug_permission": permission}, 200)
	}
	change("noone")
	c.JSON("GET", base+"debugging-key", nil, 403)
	c.JSON("GET", base+"readme", nil, 422)
	readme := base + "readme?plugin_unique_identifier=" + mock.Identifier
	for param, want := range map[string]string{"": "README", "&language=zh-Hans": "说明", "&language=ja-JP": ""} {
		if got := c.JSON("GET", readme+param, nil, 200); got["readme"] != want {
			t.Fatal(got)
		}
	}
	change("admins")
	if got := c.JSON("GET", base+"debugging-key", nil, 200); got["key"] != "test-key" || got["host"] != "plugins.test" || got["port"] != float64(5999) || len(got) != 3 {
		t.Fatal(got)
	}
	plan := &pluginPlan{SaaSPort: c.Auth.SaaS}
	c.Auth.Config.Edition = "CLOUD"
	c.Auth.SaaS = plan
	c.SignIn()
	for tier, code := range map[string]int{"team": 200, "professional": 200, "sandbox": 403, "error": 503} {
		plan.plan.Store(tier)
		c.JSON("GET", base+"debugging-key", nil, code)
	}
	if issued.Load() != 3 {
		t.Fatal("issued debugging keys:", issued.Load())
	}
}
