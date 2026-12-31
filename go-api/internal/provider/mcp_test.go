package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestMCPSettings(t *testing.T) {
	var s *usecase.Service
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { t.Error(call.Path); http.NotFound(w, r) })
	c := serveConfigured(t, d, func(svc *usecase.Service) { s = svc })
	c.Login()
	ctx := context.Background()
	sc := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	secret := "sample-client-secret"
	settings := usecase.MCPSettings{Name: "Documents", Server: "docs", Address: "https://mcp.example.org/private/file?token=sample", Icon: "D", IconType: "emoji", Background: "#fff", Timeout: 33, ReadTimeout: 120, Headers: map[string]string{"X-Api-Key": "sample-header-token"}, Auth: &usecase.MCPAuthentication{ClientID: "docs-client-id", Secret: &secret}}
	var calls int
	var fail error
	s.DiscoverMCP = func(ctx context.Context, tenant string, row domain.MCPTool) ([]obj, error) {
		calls++
		if tenant != sc.Tenant || strings.Contains(row.URL, "private") || strings.Contains(row.Credentials, secret) || strings.Contains(row.Headers, "sample-header-token") {
			t.Fatal("plaintext settings in discovery record")
		}
		return []obj{{"name": "read", "inputSchema": obj{"type": "object", "properties": obj{"query": obj{"type": "string"}}}}}, fail
	}
	id, err := s.SaveMCP(ctx, sc, "", settings)
	if err != nil || id == "" || calls != 1 {
		t.Fatalf("create %v %d", err, calls)
	}
	details := func() obj {
		t.Helper()
		v, err := s.MCPDetails(ctx, sc, id)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(v)
		if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "sample") || strings.Contains(string(raw), "docs-client-id") {
			t.Fatal("unmasked settings")
		}
		return v
	}
	for _, ref := range []string{id, settings.Server} {
		migrated, err := s.MigrationMCP(ctx, sc.Tenant, ref)
		data, _ := json.Marshal(migrated)
		if err != nil || migrated["id"] != id || migrated["server_url"] != settings.Address || migrated["icon"] != "D" ||
			!strings.Contains(string(data), "sample-header-token") || strings.Contains(string(data), secret) ||
			strings.Contains(string(data), "docs-client-id") || !strings.Contains(string(data), `"authentication":null`) ||
			!strings.Contains(string(data), `"name":"read"`) || calls != 1 {
			t.Fatalf("private migration fields: %v", err)
		}
	}
	v := details()
	if v["server_url"] != "https://mcp.example.org/******" || v["is_team_authorization"] != true || v["is_dynamic_registration"] != false || len(v["tools"].([]obj)) != 1 {
		t.Fatal("incomplete response")
	}
	settings.Auth.ClientID = v["authentication"].(domain.Credentials)["client_id"].(string)
	masked := v["authentication"].(domain.Credentials)["client_secret"].(string)
	settings.Auth.Secret = &masked
	settings.Headers["X-Api-Key"] = v["masked_headers"].(domain.Credentials)["X-Api-Key"].(string)
	settings.Address = domain.Hidden
	settings.Name = "Reports"
	if _, err = s.SaveMCP(ctx, sc, id, settings); err != nil || calls != 1 {
		t.Fatalf("edit %v %d", err, calls)
	}
	saved := details()
	if saved["name"] != "Reports" || saved["authentication"].(domain.Credentials)["client_secret"] != masked || saved["masked_headers"].(domain.Credentials)["X-Api-Key"] != settings.Headers["X-Api-Key"] {
		t.Fatal("masked values not retained")
	}
	if err = s.RefreshMCP(ctx, sc, id); err != nil || calls != 2 {
		t.Fatal("refresh", err)
	}
	settings.Address = "https://new.example.org/mcp"
	if _, err = s.SaveMCP(ctx, sc, id, settings); err == nil || calls != 2 {
		t.Fatal("copied masked headers to new origin")
	}
	settings.Headers = nil
	if _, err = s.SaveMCP(ctx, sc, id, settings); err == nil || calls != 2 {
		t.Fatal("copied masked client to new origin")
	}
	settings.Auth = nil
	fail = errors.New("unreachable")
	if _, err = s.SaveMCP(ctx, sc, id, settings); err == nil || calls != 3 || details()["server_url"] != v["server_url"] {
		t.Fatal("failed preflight changed original")
	}
	fail = &domain.MCPChallenge{}
	if _, err = s.SaveMCP(ctx, sc, id, settings); err != nil || calls != 4 {
		t.Fatal("auth challenge", err)
	}
	v = details()
	if v["is_team_authorization"] != false || len(v["tools"].([]obj)) != 0 || v["authentication"] != nil || v["is_dynamic_registration"] != true || len(v["masked_headers"].(domain.Credentials)) != 0 {
		t.Fatal("old authorization retained after URL change")
	}
	if err = s.RefreshMCP(ctx, sc, id); err == nil || calls != 4 {
		t.Fatal("refresh before auth")
	}
	settings.Name, settings.Server, settings.Address = "Offline", "offline", "https://offline.example.org/mcp"
	fail = errors.New("offline")
	id, err = s.SaveMCP(ctx, sc, "", settings)
	if err != nil || calls != 5 || details()["is_team_authorization"] != false {
		t.Fatal("offline provider", err)
	}
}

func TestMCPConsole(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { t.Error(call.Path); http.NotFound(w, r) })
	calls := 0
	var svc *usecase.Service
	c := serveConfigured(t, d, func(s *usecase.Service) {
		svc = s
		svc.DiscoverMCP = func(ctx context.Context, tenant string, row domain.MCPTool) ([]obj, error) {
			calls++
			return []obj{{"name": "find", "inputSchema": obj{"type": "object"}}}, nil
		}
	})
	c.Login()
	const path = ws + "tool-provider/mcp"
	body := obj{"name": "Library", "icon_type": "emoji", "icon": "B", "server_identifier": "library", "server_url": "https://example.com/private", "configuration": obj{"timeout": "15.5"}, "authentication": obj{}, "identity_mode": "unknown"}
	c.JSON("POST", path, body, 422)
	body["identity_mode"] = "idp_token"
	got := c.JSON("POST", path, body, 200)
	id := got["id"].(string)
	if len(got["tools"].([]any)) != 1 || got["identity_mode"] != "off" || got["configuration"].(obj)["timeout"] != 15.5 || got["configuration"].(obj)["sse_read_timeout"] != float64(300) {
		t.Fatal("configuration")
	}
	body["provider_id"], body["name"], body["server_url"] = id, "Reference", domain.Hidden
	if c.JSON("PUT", path, body, 200)["result"] != "success" || c.JSON("GET", path+"/tools/"+id, nil, 200)["name"] != "Reference" || calls != 1 {
		t.Fatal("edit")
	}
	if c.JSON("GET", path+"/update/"+id, nil, 200)["tools"].([]any)[0].(obj)["name"] != "find" || calls != 2 {
		t.Fatal("refresh")
	}
	t.Setenv("FILES_URL", "https://files.example.test/")
	const iconID = "b6262bb5-97e2-4257-8343-a25d5fa9e552"
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO upload_files(id,tenant_id,created_by_role,created_by,storage_type,key,name,size,extension,mime_type)
 VALUES($1,$2,'account',$3,'local','img','pic.png',7,'png','image/png')`, iconID, c.Tenant, c.Account)
	body["icon_type"], body["icon"] = "url", iconID
	c.JSON("PUT", path, body, 200)
	check := func(raw any) {
		t.Helper()
		link, _ := raw.(string)
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "https" || u.Host != "files.example.test" || u.Path != "/files/"+iconID+"/file-preview" {
			t.Fatal("wrong icon location")
		}
		q := u.Query()
		p := crypto.Preview{Secret: c.Auth.Config.SecretKey, Timeout: time.Minute}
		if !p.Verify("file", iconID, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), time.Now()) {
			t.Fatal("invalid icon signature")
		}
	}
	check(c.JSON("GET", path+"/tools/"+id, nil, 200)["icon"])
	export, err := svc.MigrationMCP(t.Context(), c.Tenant, id)
	if err != nil || export["icon_type"] != "url" {
		t.Fatal(err)
	}
	check(export["icon"])
	refs := []domain.ToolRef{{Kind: "mcp", ID: id}, {Kind: "mcp", ID: "library"}}
	icons, err := svc.ToolLogIcons(t.Context(), c.Tenant, refs)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		check(icons[ref])
	}
	c.JSON("DELETE", path, obj{"provider_id": id}, 200)
	c.JSON("GET", path+"/tools/"+id, nil, 404)
}

func TestRestoreMCPWithoutDiscovery(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		t.Error("unexpected daemon request")
		http.NotFound(w, r)
	})
	var s *usecase.Service
	c := serveConfigured(t, d, func(svc *usecase.Service) { s = svc })
	c.Login()
	ctx := t.Context()
	sc := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	s.DiscoverMCP = func(context.Context, string, domain.MCPTool) ([]obj, error) {
		t.Fatal("unexpected discovery during import")
		return nil, nil
	}
	settings := usecase.MCPSettings{Name: "Imported", Address: "https://mcp.example.org/secret", Server: "restored", IconType: "emoji", Icon: "D", Background: "#fff", Timeout: 30, ReadTimeout: 300,
		Headers: map[string]string{"client_id": "test-id", "client_secret": "client-token", "X-Api-Key": "private-api-key"}}
	key, err := s.RestoreMCP(ctx, sc, "", settings, []obj{{"name": "ready", "inputSchema": obj{"type": "object"}}})
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.Store.MCPConfiguration(ctx, c.Tenant, key)
	if err != nil || !row.MCP.Authed || !strings.Contains(row.MCP.Tools, "ready") || strings.Contains(row.MCP.URL, "secret") ||
		strings.Contains(row.MCP.Headers, "private-api-key") || strings.Contains(row.MCP.Headers, "client-token") {
		t.Fatal("imported catalog or encryption", err)
	}
	migrated, err := s.MigrationMCP(ctx, c.Tenant, "restored")
	if err != nil || migrated["server_url"] != settings.Address || migrated["authentication"].(obj)["client_secret"] != "client-token" {
		t.Fatal("cannot re-export", err)
	}
	settings.Address = "https://other.example.org/mcp"
	settings.Headers = nil
	if _, err := s.RestoreMCP(ctx, sc, key, settings, nil); err != nil {
		t.Fatal(err)
	}
	row, err = s.Store.MCPConfiguration(ctx, c.Tenant, key)
	if err != nil || row.MCP.Authed || row.MCP.Tools != "[]" || row.MCP.Headers != "" {
		t.Fatal("retained old server's catalog or headers", err)
	}
}
