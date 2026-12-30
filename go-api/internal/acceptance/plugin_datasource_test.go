package acceptance_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func (d *deployment) sourceCredential(plugin, source, name, owner, visibility, values string, preferred bool) string {
	d.T.Helper()
	id := uuid.NewString()
	pgtest.Exec(d.T, d.Storage.PG, `INSERT INTO datasource_providers(id,tenant_id,name,provider,plugin_id,auth_type,encrypted_credentials,user_id,is_default,expires_at,visibility)
 VALUES($1,$2,$3,$4,$5,'api-key',$6,nullif($7::text,'')::uuid,$8,-1,$9)`, id, d.Tenant, name, source, plugin, values, owner, preferred, visibility)
	return id
}

func TestPluginDefaultCredential(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	const route = "datasource-credentials/default"
	const plugin = "org/source"
	payload := object{"tenant_id": d.Tenant, "plugin_id": plugin, "provider": "site"}
	d.service("", "POST", "/inner/api/"+route, payload, 404, nil)
	for field, value := range (object{"credentials": object{}, "plugin_id": "", "provider": strings.Repeat("源", 257), "tenant_id": nil}) {
		body := maps.Clone(payload)
		body[field] = value
		d.plugin(route, body, 400)
	}
	check := func(body object, id, name string, preferred bool) {
		t.Helper()
		got := d.plugin(route, body, 200)
		value, ok := got["credential"]
		if len(got) != 1 || !ok {
			t.Fatal(got)
		}
		if id == "" {
			if value != nil {
				t.Fatal(value)
			}
			return
		}
		row, ok := value.(object)
		if !ok || !maps.Equal(row, object{"id": id, "name": name, "type": "api-key", "is_default": preferred}) {
			t.Fatal(got)
		}
	}
	check(payload, "", "", false)
	const secret = `{"key":"private"}`
	d.sourceCredential(plugin, "site", "Only me", d.Account, "only_me", secret, true)
	d.sourceCredential(plugin, "site", "Partial", d.Account, "partial_members", secret, false)
	d.sourceCredential(plugin, "other", "Other", "", "only_me", secret, true)
	d.sourceCredential("org/other", "site", "Other", "", "only_me", secret, true)
	check(payload, "", "", false)
	shared := d.sourceCredential(plugin, "site", "Z", d.Account, "all_team_members", secret, false)
	first := d.sourceCredential(plugin, "site", "ßource", "", "only_me", secret, false)
	check(payload, first, "ßource", false)
	pgtest.Exec(t, db, "UPDATE datasource_providers SET is_default=(id=$1) WHERE tenant_id=$2", shared, d.Tenant)
	check(payload, shared, "Z", true)
	payload["tenant_id"] = uuid.NewString()
	check(payload, "", "", false)
}

const sourcePluginID = "org/sources"

func sourceIdentity(name string) (string, string) {
	switch name {
	case "firecrawl":
		return "langgenius/firecrawl_datasource", "crawl"
	case "notion_datasource":
		return "langgenius/notion_datasource", "notion_datasource"
	default:
		return sourcePluginID, "entry"
	}
}

func sourceDaemon(t *testing.T) *mock.Daemon {
	t.Helper()
	kinds := map[string]string{"docs": "online_document", "drive": "online_drive", "web": "website_crawl", "firecrawl": "website_crawl", "notion_datasource": "online_document"}
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "management/datasource" {
			name := c.Query.Get("provider")
			plugin, entry := sourceIdentity(name)
			if c.Query.Get("plugin_id") != plugin || kinds[name] == "" {
				http.NotFound(w, r)
				return
			}
			mock.Reply(w, object{"tenant_id": c.Tenant, "provider": name, "plugin_id": plugin, "plugin_unique_identifier": plugin + ":1.0@abc",
				"declaration": object{"identity": object{"name": name}, "provider_type": kinds[name],
					"datasources":        []object{{"identity": object{"name": entry}}},
					"credentials_schema": []object{{"type": "secret-input", "name": "token", "required": true}, {"type": "secret-input", "name": "second", "required": true}}}})
			return
		}
		if !strings.HasPrefix(c.Path, "dispatch/datasource/") {
			if !mock.Model(w, c) {
				t.Error(c.Path)
			}
			return
		}
		data := c.Body["data"].(object)
		name := data["provider"].(string)
		user, _ := c.Body["user_id"].(string)
		creds, _ := data["credentials"].(object)
		plugin, entry := sourceIdentity(name)
		if uuid.Validate(user) != nil || c.Plugin != plugin || c.Identifier != plugin+":1.0@abc" || creds["token"] != "hidden-"+name || creds["second"] != "secret-"+name {
			t.Error("wrong plugin, actor or credentials")
			http.NotFound(w, r)
			return
		}
		if c.Path == "dispatch/datasource/validate_credentials" {
			mock.Send(w, object{"result": true})
			return
		}
		if data["datasource"] != entry || len(data) != 4 {
			t.Error("unexpected source payload")
		}
		switch c.Path {
		case "dispatch/datasource/get_online_document_pages":
			if data["datasource_parameters"].(object)["limit"] != 1.0 {
				t.Error("missing document parameters")
			}
			for _, next := range []any{"more", nil} {
				mock.Send(w, object{"next_cursor": next, "result": []object{{"workspace_id": "s", "total": 1, "pages": []object{{"page_id": "a", "page_name": "doc", "has_children": true, "type": "page", "last_edited_time": "2026"}}}}})
			}
		case "dispatch/datasource/get_online_document_page_content":
			if !maps.Equal(data["page"].(object), object{"workspace_id": "s", "page_id": "a", "type": "page"}) {
				t.Error("malformed page")
			}
			mock.Send(w, object{"type": "text", "message": object{"text": "文档"}})
		case "dispatch/datasource/get_website_crawl":
			if data["datasource_parameters"].(object)["url"] != "https://unit.test" {
				t.Error("crawl input")
			}
			mock.Send(w, object{"result": object{"status": "completed", "total": 1, "completed": 1, "web_info_list": []object{{"source_url": "https://unit.test", "title": "site", "content": "body", "description": "desc"}}}})
		case "dispatch/datasource/online_drive_browse_files":
			if !maps.Equal(data["request"].(object), object{"prefix": "dir", "bucket": nil, "max_keys": 20.0, "next_page_parameters": nil}) {
				t.Error("drive defaults")
			}
			mock.Send(w, object{"result": []object{{"files": []object{{"id": "file", "name": "a", "size": 2, "type": "file", "remote_metadata": object{"etag": "etag", "version_id": "v1", "token": "discard"}}}}}})
		case "dispatch/datasource/online_drive_download_file":
			if !maps.Equal(data["request"].(object), object{"id": "file", "bucket": ""}) {
				t.Error("file selector")
			}
			mock.Send(w, object{"type": "blob_chunk", "message": object{"id": "data", "blob": "AP8=", "sequence": 1, "end": true, "total_length": 2}, "meta": object{"remote_metadata": object{"etag": "etag"}}})
		default:
			t.Error(c.Path)
		}
	})
}

func (d *deployment) bindSource(name string) string {
	d.T.Helper()
	plugin, _ := sourceIdentity(name)
	route := "auth/plugin/datasource/" + plugin + "/" + name
	d.JSON("POST", route, object{"name": "Main", "credentials": object{"token": "hidden-" + name, "second": "secret-" + name}}, 200)
	row := d.JSON("GET", route, nil, 200)["result"].([]any)[0].(object)
	return row["id"].(string)
}

func TestPluginDatasource(t *testing.T) {
	daemon := sourceDaemon(t)
	d := isolated(t, pgtest.Open(t), daemon)
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	ids := map[string]string{}
	for _, name := range []string{"drive", "docs", "web"} {
		ids[name] = d.bindSource(name)
	}
	const route = "invoke/datasource"
	payload := func(name, kind, op string) object {
		return object{"tenant_id": d.Tenant, "user_id": "runtime", "provider": sourcePluginID + "/" + name, "datasource": "entry", "datasource_type": kind, "operation": op, "credential_id": ids[name]}
	}
	valid := payload("docs", "online_document", "validate_credentials")
	d.service("", "POST", "/inner/api/"+route, valid, 404, nil)
	for key, value := range (object{"credentials": object{"token": "raw"}, "user_id": "", "provider": strings.Repeat("x", 769), "datasource_type": "bad", "request": object{}, "page": object{}, "operation": "get_website_crawl", "datasource_parameters": nil}) {
		body := maps.Clone(valid)
		body[key] = value
		d.plugin(route, body, 400)
	}
	before := len(daemon.Calls())
	for key, value := range (object{"credential_id": ids["web"], "datasource": "other", "datasource_type": "online_drive", "provider": "org/other/docs"}) {
		body := maps.Clone(valid)
		body[key] = value
		events := d.pluginStream(route, body)
		if len(events) != 1 || events[0]["data"] != nil || events[0]["error"] == "" {
			t.Fatal(events)
		}
	}
	for _, call := range daemon.Calls()[before:] {
		if call.Path != "management/datasource" {
			t.Fatal("unbound credential dispatched")
		}
	}
	check := func(b object, count int, want string) {
		t.Helper()
		events := d.pluginStream(route, b)
		raw, _ := json.Marshal(events)
		if len(events) != count || !strings.Contains(string(raw), want) || strings.Contains(string(raw), "discard") || strings.Contains(string(raw), "secret-") {
			t.Fatal(events)
		}
	}
	check(valid, 1, `"result":true`)
	pages := payload("docs", "online_document", "get_online_document_pages")
	pages["datasource_parameters"] = object{"limit": 1}
	check(pages, 2, `"next_cursor":"more"`)
	doc := payload("docs", "online_document", "get_online_document_page_content")
	d.plugin(route, doc, 400)
	doc["page"] = object{"workspace_id": "s", "page_id": "a", "type": "page", "unknown": true}
	check(doc, 1, "文档")
	site := payload("web", "website_crawl", "get_website_crawl")
	site["datasource_parameters"] = object{"url": "https://unit.test"}
	check(site, 1, `"content":"body"`)
	drive := payload("drive", "online_drive", "online_drive_browse_files")
	drive["request"] = object{"prefix": "dir"}
	check(drive, 1, `"version_id":"v1"`)
	drive["operation"] = "online_drive_download_file"
	check(drive, 1, "Invalid drive request.")
	drive["request"] = object{"id": "file", "bucket": nil}
	check(drive, 1, `"blob":"AP8="`)
}
