package provider_test

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestPluginAssets(t *testing.T) {
	const id = "langgenius/demo:1.0.0@0123456789abcdef0123456789abcdef"
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/models":
			p := obj{"provider": "demo", "icon_small": obj{"en_US": "main.svg", "zh_Hans": "cn.png"}, "icon_small_dark": obj{"en_US": "dark.svg"}}
			mock.Reply(w, []obj{{"tenant_id": c.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": p}})
		case "asset/main.svg", "asset/cn.png", "asset/dark.svg":
			_, _ = io.WriteString(w, c.Path)
		case "extract-asset/":
			if c.Query.Get("plugin_unique_identifier") != id || c.Query.Get("file_path") != "assets/file.txt" {
				t.Error("invalid package request")
			}
			_, _ = io.WriteString(w, "binary\x00asset")
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	c.Login()
	pub := func(path string, status int, mime, want string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", c.URL+"/console/api/workspaces/"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatal(path, res.StatusCode, err)
		}
		if status == 200 && (string(raw) != want || res.Header.Get("Content-Type") != mime || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox")) {
			t.Fatal(path, res.Header, string(raw))
		}
	}
	base := c.Tenant + "/model-providers/" + mock.Provider + "/"
	pub(base+"icon_small/en_US", 200, "image/svg+xml", "asset/main.svg")
	pub(base+"ICON_SMALL/zh_Hans", 200, "image/png", "asset/cn.png")
	pub(base+"icon_small_dark/ja_JP", 200, "image/svg+xml", "asset/dark.svg")
	pub("current/plugin/icon?tenant_id="+c.Tenant+"&filename=main.svg", 200, "image/svg+xml", "asset/main.svg")
	auth := "current/plugin/asset?plugin_unique_identifier=" + url.QueryEscape(id) + "&file_name="
	pub(auth+"assets/file.txt", 401, "", "")
	raw := c.Do("GET", "/console/api/workspaces/"+auth+"assets/file.txt&tenant_id=other", "", nil, 200)
	if string(raw) != "binary\x00asset" {
		t.Fatal("bad file bytes")
	}
	n := len(d.Calls())
	pub(base+"unknown/en_US", 400, "", "")
	pub("bad/model-providers/demo/icon_small/en_US", 400, "", "")
	pub("current/plugin/icon?tenant_id="+c.Tenant+"&filename=foo%2Fmain.svg", 400, "", "")
	c.Do("GET", "/console/api/workspaces/"+auth+"%2E%2E%2Fother", "", nil, 400)
	if n != len(d.Calls()) {
		t.Fatal("invalid argument reached the daemon")
	}
	for _, call := range d.Calls() {
		if call.Tenant != c.Tenant {
			t.Fatal("wrong tenant")
		}
	}
}
