package acceptance_test

import (
	"encoding/json"
	"slices"
	"testing"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestOpenNodeTypes(t *testing.T) {
	registry := (nodes.Runtime{}).Registry()
	latest := map[string]string{}
	for key := range registry {
		item := app.NodeType{Type: key.Type, Version: key.Version}
		if !json.Valid(item.Schema()) {
			t.Fatal("missing executable node schema", key)
		}
		latest[key.Type] = max(latest[key.Type], key.Version)
	}
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.env = append(d.env, "HTTP_REQUEST_MAX_READ_TIMEOUT=134", "SSRF_DEFAULT_MAX_RETRIES=4")
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/node-types"
	d.service("invalid", "GET", base, nil, 401)
	rows := d.json(token, "GET", base, nil, 200)["data"].([]any)
	if len(rows) != len(latest) {
		t.Fatal(len(rows), len(latest))
	}
	var order []string
	for _, v := range rows {
		row := v.(object)
		name := row["type"].(string)
		if latest[name] != row["version"] {
			t.Fatal(name, row, latest)
		}
		delete(latest, name)
		order = append(order, name)
		got := d.json(read, "GET", base+"/"+name, nil, 200)
		if got["type"] != name || got["version"] != row["version"] {
			t.Fatal(name, got)
		}
		schema := got["schema"].(object)
		fields := schema["properties"].(object)
		cfg := got["default_config"].(object)
		switch name {
		case "http-request":
			c := cfg["config"].(object)
			if c["timeout"].(object)["read"] != float64(134) || cfg["retry_config"].(object)["max_retries"] != float64(4) || len(c["body"].(object)["data"].([]any)) != 0 {
				t.Fatal(cfg)
			}
		case "tool":
			if fields["end_user_auth"] == nil || fields["credential_source"] == nil {
				t.Fatal(name)
			}
		case "agent":
			if fields["agent_node_kind"].(object)["const"] != "dify_agent" {
				t.Fatal(name)
			}
		case "human-input":
			if got["version"] != "1" || fields["delivery_methods"] == nil || len(cfg) > 0 {
				t.Fatal(name)
			}
		}
	}
	if len(latest) != 0 || !slices.IsSorted(order) {
		t.Fatal(latest, order)
	}
	if missing := d.json(token, "GET", base+"/future", nil, 404); missing["code"] != "node_type_not_found" || missing["hint"] == nil {
		t.Fatal(missing)
	}
}
