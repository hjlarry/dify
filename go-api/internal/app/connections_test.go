package app_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	providers "github.com/langgenius/dify/go-api/internal/provider/usecase"
)

const personalGraph = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[]}},
 {"id":"a","data":{"type":"tool","title":"Search","provider_type":"plugin","provider_id":"org/demo/search","tool_name":"find","credential_source":"end_user","test_credential_id":"DEBUG","end_user_auth":{"allowed_credential_types":["api-key","oauth2"],"oauth_client_type":"custom","purpose":"Find"}}},
 {"id":"b","data":{"type":"tool","provider_type":"plugin","provider_id":"org/demo/search","tool_name":"read","credential_source":"reuse_node","reuse_node_id":"a"}}],"edges":[]}`
const personalArtifact = "org/demo:0.1.0@abcdef"

type personalDaemon struct {
	providers.Daemon
	reads, assets atomic.Int32
	upgraded      atomic.Bool
}

func (d *personalDaemon) ToolProvider(_ context.Context, _ string, id provider.ID) (provider.ToolProvider, error) {
	artifact := personalArtifact
	if d.upgraded.Load() {
		artifact += "1"
	}
	return provider.ToolProvider{ID: id, Identifier: artifact, Declaration: obj{"identity": obj{"label": obj{"en_US": "Search", "zh_Hans": "搜索"}, "icon": "icon.png"}}}, nil
}

func (d *personalDaemon) Manifest(_ context.Context, _, id string) (obj, error) {
	return obj{"verified": id == personalArtifact}, nil
}
func (d *personalDaemon) Readme(_ context.Context, _, id, language string) (string, error) {
	d.reads.Add(1)
	return id + "-" + language, nil
}
func (d *personalDaemon) Asset(_ context.Context, _, id, name string) ([]byte, error) {
	d.assets.Add(1)
	return []byte(id + "-" + name), nil
}

func personalHost(t *testing.T) (*shared, *personalDaemon) {
	h := shareHost(t, personalGraph)
	d := &personalDaemon{Daemon: h.svc.Personal.Daemon}
	h.svc.Personal.Daemon = d
	return h, d
}

func TestPublishedPersonalTools(t *testing.T) {
	h, d := personalHost(t)
	parameters := func() obj { return h.web("GET", "parameters", nil, 200) }
	p := parameters()
	revision := p["connection_revision"]
	req := p["connection_requirements"].([]any)
	if len(req) != 1 || revision == nil || p["requires_end_user_connections"] != true {
		t.Fatal(p)
	}
	item := req[0].(obj)
	if item["provider_label"] != "搜索" || item["verified"] != true || item["plugin_unique_identifier"] != personalArtifact || item["icon_dark"] != nil || !strings.HasSuffix(item["icon"].(string), "&filename=icon.png") || len(item["node_ids"].([]any)) != 2 || item["test_credential_id"] != nil || item["tool_name"] != nil {
		t.Fatal(item)
	}
	q := "?plugin_unique_identifier=" + personalArtifact
	if doc := h.web("GET", "connections/readme"+q, nil, 200); doc["readme"] != personalArtifact+"-en-US" {
		t.Fatal(doc)
	}
	path := "/api/connections/asset" + q + "&file_name="
	body, header := h.request("GET", path+"docs/image.png", "", nil, false, 200)
	if string(body) != personalArtifact+"-docs/image.png" || header.Get("Cache-Control") != "no-store" || header.Get("Content-Type") != "application/octet-stream" {
		t.Fatal(body, header)
	}
	for _, bad := range []string{"%2e%2e/file", "a//b", "a%5Cb", "a%01b"} {
		h.request("GET", path+bad, "", nil, false, 400)
	}
	pgtest.Exec(t, h.Storage.PG, `INSERT INTO tool_oauth_tenant_clients(tenant_id,plugin_id,provider,enabled,encrypted_oauth_params) VALUES($1,'org/demo','search',false,'sealed')`, h.Tenant)
	if parameters()["connection_revision"] != revision {
		t.Fatal("disabled client changed revision")
	}
	pgtest.Exec(t, h.Storage.PG, `UPDATE tool_oauth_tenant_clients SET enabled=true WHERE tenant_id=$1`, h.Tenant)
	changed := parameters()["connection_revision"]
	if changed == revision {
		t.Fatal("enabling a client did not change revision")
	}
	d.upgraded.Store(true)
	after := parameters()
	if after["connection_revision"] == changed || after["connection_requirements"].([]any)[0].(obj)["verified"] != false {
		t.Fatal(after)
	}
	h.web("GET", "connections/readme"+q, nil, 400)
	h.request("GET", path+"docs/image.png", "", nil, false, 400)
	if d.assets.Load() != 1 || d.reads.Load() != 1 {
		t.Fatal("access to wrong artifact")
	}
}
