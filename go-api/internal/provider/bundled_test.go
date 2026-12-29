package provider_test

import (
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
		res.Body.Close()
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
