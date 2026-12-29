package transport_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestBuiltinTemplates(t *testing.T) {
	t.Setenv("HOSTED_FETCH_APP_TEMPLATES_MODE", "builtin")
	f := setup(t)
	const root = "/explore/apps"
	list := f.call("GET", root+"?language=unknown", "", 200)
	apps := list["recommended_apps"].([]any)
	if len(apps) != 20 || len(list["categories"].([]any)) == 0 {
		t.Fatal("missing builtin templates")
	}
	learn := f.call("GET", root+"/learn-dify?language=zh-Hans", "", 200)
	if len(learn) != 1 || len(learn["recommended_apps"].([]any)) != 3 {
		t.Fatal(learn)
	}
	for _, raw := range apps {
		item := raw.(map[string]any)
		id := item["app_id"].(string)
		info := item["app"].(map[string]any)
		detail := f.call("GET", root+"/"+id, "", 200)
		if info["mode"] != detail["mode"] || detail["can_trial"] != false || item["can_trial"] != false || info["id"] != id {
			t.Fatal(id)
		}
		result := f.importDSL(detail["export_data"].(string), "", "", 200)
		if result["status"] != "completed-with-warnings" && result["status"] != "completed" {
			t.Error(info["name"], result)
		}
	}
	if e := f.call("GET", root+"/8f4d27ed-80e7-400a-8489-3ed24fba4534", "", 404); e["code"] != "recommended_app_not_found" {
		t.Fatal(e)
	}
}

func TestRemoteTemplates(t *testing.T) {
	var calls atomic.Int32
	const id = "0430614e-549a-4aa8-b2af-7ca33cbf0820"
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("forwarded browser credentials")
		}
		switch r.RequestURI {
		case "/apps?language=ja-JP":
			fmt.Fprintf(w, `{"categories":["Docs"],"recommended_apps":[{"app_id":"%s","app":{"id":"%s","mode":"agent","name":"Docs","extra":"hidden"},"can_trial":true}]}`, id, id)
		case "/apps/" + id:
			fmt.Fprintf(w, `{"id":"%s","name":"Docs","mode":"agent","package_url":"https://example.org/template.ifpkg","extra":"hidden"}`, id)
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	t.Setenv("HOSTED_FETCH_APP_TEMPLATES_MODE", "remote")
	t.Setenv("HOSTED_FETCH_APP_TEMPLATES_REMOTE_DOMAIN", remote.URL)
	t.Setenv("HOSTED_FETCH_APP_TEMPLATES_CACHE_TTL", "60")
	f := setup(t)
	for range 2 {
		list := f.call("GET", "/explore/apps?language=ja-JP", "", 200)
		first := list["recommended_apps"].([]any)[0].(map[string]any)
		if first["can_trial"] != false || first["app_id"] != id || first["app"].(map[string]any)["extra"] != nil {
			t.Fatal(first)
		}
	}
	d := f.call("GET", "/explore/apps/"+id, "", 200)
	if d["extra"] != nil || d["export_data"] != "" || d["package_url"] == nil || calls.Load() != 2 {
		t.Fatal(d, calls.Load())
	}
	remote.Close()
	fallback := f.call("GET", "/explore/apps", "", 200)
	if len(fallback["recommended_apps"].([]any)) != 20 {
		t.Fatal("missing local fallback")
	}
}
