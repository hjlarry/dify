package provider_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestBundledToolCategory(t *testing.T) {
	const path = ws + "plugin/tool/list"
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/tool/list" {
			t.Error(c.Path)
			http.NotFound(w, r)
			return
		}
		mock.Reply(w, obj{"list": []obj{}, "has_more": true})
	})
	c := serve(t, d)
	c.Auth.Config.ToolIconCacheSeconds = 120
	c.Login()
	c.JSON("GET", ws+"plugin/invalid/list", nil, 400)
	c.Do("GET", "/console/api/"+ws+"plugin/invalid/fetch", "", nil, 404)
	result := c.JSON("GET", path, nil, 200)
	providers := result["builtin_tools"].([]any)
	if len(providers) != 4 || result["has_more"] != true || len(result["plugins"].([]any)) != 0 {
		t.Fatal(result)
	}
	for i, name := range []string{"audio", "code", "time", "webscraper"} {
		row := providers[i].(obj)
		if row["name"] != name || row["id"] != name || row["plugin_id"] != nil || row["is_team_authorization"] != true || row["allow_delete"] != false || len(row["tools"].([]any)) != 0 {
			t.Fatal(row)
		}
		req, err := http.NewRequestWithContext(t.Context(), "GET", c.URL+row["icon"].(string), nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(res.Header.Get("Cache-Control"), "max-age=120") || !strings.Contains(string(b), "<svg") {
			t.Fatal(name, res.StatusCode, res.Header, err)
		}
	}
	tools := func(q string) []any { return c.JSON("GET", path+q, nil, 200)["builtin_tools"].([]any) }
	if rows := tools("?language=zh_Hans&query=时间&tags=utilities&tags=other"); len(rows) != 1 || rows[0].(obj)["name"] != "time" {
		t.Fatal(rows)
	}
	if rows := tools("?query=Code&tags=utilities"); len(rows) != 0 {
		t.Fatal(rows)
	}
	c.Auth.Config.ToolIncludes = []string{"code", "audio"}
	c.Auth.Config.ToolExcludes = []string{"audio"}
	if rows := tools(""); len(rows) != 1 || rows[0].(obj)["name"] != "code" {
		t.Fatal(rows)
	}
}

func TestBundledToolDiscovery(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/models", "management/tools":
			mock.Reply(w, []obj{})
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	c.Login()
	const base = ws + "tool-provider/builtin/"
	list := func(path string, n int) []obj {
		t.Helper()
		raw := c.Do("GET", "/console/api/"+path, "", nil, 200)
		var values []obj
		if json.Unmarshal(raw, &values) != nil || len(values) != n {
			t.Fatal(path, len(values), n)
		}
		return values
	}
	list(base+"time/tools", 5)
	list(base+"time/credential/schema/api-key", 0)
	list(base+"time/credentials", 0)
	info := c.JSON("GET", base+"time/credential/info", nil, 200)
	if len(info["credentials"].([]any)) != 0 || len(info["supported_credential_types"].([]any)) != 0 {
		t.Fatal(info)
	}
	c.JSON("GET", base+"time/info", nil, 400)
	c.JSON("POST", base+"time/add", obj{"type": "api-key", "credentials": obj{}}, 400)
	if len(d.Calls()) != 0 {
		t.Fatal("local catalog crossed into plugin dispatch")
	}
	for _, audio := range list(base+"audio/tools", 2) {
		params := audio["parameters"].([]any)
		if len(params) != 2 || params[1].(obj)["name"] != "model" || len(params[1].(obj)["options"].([]any)) != 0 {
			t.Fatal(params)
		}
	}
	c.Auth.Config.ToolIncludes = []string{"time", "code"}
	c.Auth.Config.ToolExcludes = []string{"code"}
	if v := list(ws+"tools/builtin", 1); v[0]["id"] != "time" {
		t.Fatal(v)
	}
}

func TestToolLabels(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		t.Error("unexpected daemon request", c.Path)
	})
	c := serve(t, d)
	c.Login()
	var labels []obj
	raw := c.Do("GET", "/console/api/"+ws+"tool-labels", "", nil, 200)
	if err := json.Unmarshal(raw, &labels); err != nil || len(labels) != 17 {
		t.Fatal(err, len(labels))
	}
	for i, want := range strings.Fields("search image videos weather finance design travel social news medical productivity education business entertainment utilities other rag") {
		label := labels[i]
		if label["name"] != want || !strings.Contains(label["icon"].(string), "<svg") || label["label"].(obj)["en_US"] == "" {
			t.Fatal(want)
		}
	}
}
