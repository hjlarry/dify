package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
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
	reads, assets         atomic.Int32
	upgraded              atomic.Bool
	checks                atomic.Int32
	lastCheck             atomic.Pointer[provider.Dispatch]
	revoked               atomic.Pointer[provider.Dispatch]
	revocations           atomic.Int32
	exchanges             atomic.Int32
	issued                atomic.Pointer[provider.Dispatch]
	exchanged             atomic.Pointer[provider.Dispatch]
	changedDuringExchange atomic.Bool
	refreshes             atomic.Int32
	onCheck               func()
	refreshMode           string
}

func (d *personalDaemon) ToolProvider(_ context.Context, _ string, id provider.ID) (provider.ToolProvider, error) {
	artifact := personalArtifact
	if d.upgraded.Load() {
		artifact += "1"
	}
	return provider.ToolProvider{ID: id, Identifier: artifact, Declaration: obj{
		"tools":              []any{obj{"identity": obj{"name": "find"}}, obj{"identity": obj{"name": "read"}}},
		"credentials_schema": []any{obj{"type": "secret-input", "name": "key", "required": true, "default": "redacted"}},
		"oauth_schema":       obj{"credentials_schema": []any{obj{"name": "access_token", "type": "secret-input"}}, "client_schema": []any{obj{"name": "client_id", "type": "text-input"}}},
		"identity":           obj{"label": obj{"en_US": "Search", "zh_Hans": "搜索"}, "icon": "icon.png"}}}, nil
}

func (d *personalDaemon) Manifest(_ context.Context, _, id string) (obj, error) {
	return obj{"verified": id == personalArtifact, "tool": obj{"identity": obj{"name": "search"}, "oauth_schema": obj{"client_schema": []any{obj{"type": "text-input", "name": "client_id"}}}}}, nil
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
	h.Auth.Config.AnonymousEndUserAuth = true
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

func seedGuestConnections(t *testing.T, h *shared) (connection.Guest, string, string, string) {
	t.Helper()
	g := connection.Guest{App: h.app, Tenant: h.Tenant}
	if err := h.Storage.PG.QueryRow(t.Context(), `SELECT id::text FROM end_users WHERE app_id=$1 AND session_id='guest'`, h.app).Scan(&g.User); err != nil {
		t.Fatal(err)
	}
	first := "10000000-0000-4000-9000-000000000001"
	second := "20000000-0000-4000-9000-000000000002"
	other := uuid.NewString()
	pgtest.Exec(t, h.Storage.PG, `INSERT INTO end_user_connections(id,tenant_id,end_user_id,provider,credential_type,name,encrypted_credentials,status,oauth_client_source,account_label)
 VALUES($1,$4,$5,'org/demo/search','api-key','My key','secret','connected',NULL,NULL),
 ($2,$4,$5,'org/demo/search','oauth2','OAuth','secret','connected','workspace','alice@example.com'),
 ($3,$4,$6,'org/demo/search','api-key','Another visitor','secret','connected',NULL,NULL)`, first, second, other, g.Tenant, g.User, uuid.NewString())
	return g, first, second, other
}

func TestGuestConnectionOwnership(t *testing.T) {
	h, _ := personalHost(t)
	g, first, second, other := seedGuestConnections(t, h)
	ctx := t.Context()
	s := h.svc.Apps
	p, err := s.PersonalConnections(ctx, g, connection.Query{Limit: 1})
	if err != nil || !p.More || p.Next == nil || *p.Next != first || len(p.Data) != 1 || !p.Data[0].ManualRevocation {
		t.Fatal(p, err)
	}
	p, err = s.PersonalConnections(ctx, g, connection.Query{Limit: 1, Cursor: *p.Next})
	if err != nil || p.More || p.Next != nil || len(p.Data) != 1 || p.Data[0].ID != second || p.Data[0].Status != "reconnect_required" || *p.Data[0].AccountLabel != "al***@example.com" {
		t.Fatal(p, err)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "alice") || strings.Contains(string(b), "secret") || strings.Contains(string(b), g.User) {
		t.Fatal("leaked private identity")
	}
	row, err := s.PersonalConnection(ctx, g, first)
	if err != nil || row.Sealed != "secret" || row.Info.ID != first || row.Revision != 1 {
		t.Fatal("bad record", err)
	}
	if _, err = s.PersonalConnection(ctx, g, other); !errors.Is(err, connection.ErrNotFound) {
		t.Fatal(err)
	}
	for _, scope := range []connection.Guest{{Tenant: g.Tenant, User: g.User, App: uuid.NewString()}, {Tenant: uuid.NewString(), User: g.User, App: g.App}} {
		if _, err = s.PersonalConnection(ctx, scope, first); !errors.Is(err, connection.ErrIdentity) {
			t.Fatal(err)
		}
	}
	pgtest.Exec(t, h.Storage.PG, `UPDATE end_users SET account_id=$1 WHERE id=$2`, uuid.NewString(), g.User)
	if _, err = s.PersonalConnections(ctx, g, connection.Query{Limit: 1}); !errors.Is(err, connection.ErrIdentity) {
		t.Fatal("linked visitor admitted", err)
	}
}

func TestWebGuestConnections(t *testing.T) {
	h, _ := personalHost(t)
	g, first, second, other := seedGuestConnections(t, h)
	get := func(suffix string, status int) obj { return h.web("GET", "connections"+suffix, nil, status) }
	page := get("?limit=1&provider=org/demo/search", 200)
	if page["has_more"] != true || page["next_cursor"] != first || len(page["data"].([]any)) != 1 {
		t.Fatal(page)
	}
	next := get("?cursor="+first, 200)
	if next["next_cursor"] != nil || next["has_more"] != false || next["data"].([]any)[0].(obj)["id"] != second {
		t.Fatal(next)
	}
	if len(get("?provider=absent", 200)["data"].([]any)) != 0 {
		t.Fatal("provider filter")
	}
	for _, bad := range []string{"?provider=", "?owner=other", "?limit=101", "?limit=0", "?limit=a", "?cursor=wrong"} {
		if result := get(bad, 400); result["code"] != "invalid_param" {
			t.Fatal(result)
		}
	}
	if row := get("/"+second, 200); row["account_label"] != "al***@example.com" || row["credential_status"] != "reconnect_required" || len(row) != 11 {
		t.Fatal(row)
	}
	if row := get("/"+other, 404); row["code"] != "connection_not_found" {
		t.Fatal(row)
	}
	get("/"+other+"/revision", 404)
	for _, id := range []string{first, second} {
		rev := get("/"+id+"/revision", 200)["connection_revision"].(string)
		snapshot, err := h.svc.Apps.LoadConnectionRevision(t.Context(), g.Tenant, g.App, rev)
		if err != nil || len(snapshot.Requirements) != 0 || len(snapshot.Providers) != 1 || (len(snapshot.Providers[0].Clients) == 1) != (id == second) {
			t.Fatal(err, snapshot)
		}
	}
	h.Auth.Config.AnonymousEndUserAuth = false
	if p := h.web("GET", "parameters", nil, 200); p["allow_anonymous_end_user_auth"] != false {
		t.Fatal(p)
	}
	for _, path := range []string{"", "/" + first, "/" + second + "/revision"} {
		if reply := get(path, 401); reply["code"] != "end_user_login_required" {
			t.Fatal(reply)
		}
	}
}

func TestPersonalSchemaAdmission(t *testing.T) {
	h, d := personalHost(t)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	path := "connections/credential-schema?node_id="
	for _, node := range []string{"a", "b"} {
		b, header := h.request("GET", "/api/"+path+node+"&connection_revision="+rev, "", nil, false, 200)
		var schema []obj
		if header.Get("Cache-Control") != "no-store" || strings.Contains(string(b), "redacted") || json.Unmarshal(b, &schema) != nil || len(schema) != 1 || schema[0]["name"] != "key" || schema[0]["default"] != nil {
			t.Fatal(string(b), header)
		}
	}
	for _, q := range []string{"", "a&connection_revision=bad", "a&connection_revision=" + rev + "&tenant=other"} {
		if out := h.web("GET", path+q, nil, 400); out["code"] != "invalid_param" {
			t.Fatal(out)
		}
	}
	if out := h.web("GET", path+"s&connection_revision="+rev, nil, 400); out["code"] != "connection_configuration_invalid" {
		t.Fatal(out)
	}
	changed := func(id string) any {
		out := h.web("GET", path+"a&connection_revision="+id, nil, 409)
		if out["code"] != "connection_revision_changed" {
			t.Fatal(out)
		}
		return out["details"].(obj)["connection_revision"]
	}
	if changed(uuid.NewString()) != nil {
		t.Fatal("unknown revision disclosed current approval")
	}
	d.upgraded.Store(true)
	latest := changed(rev)
	if latest == nil || latest == rev || latest != h.web("GET", "parameters", nil, 200)["connection_revision"] {
		t.Fatal("stale revision", latest)
	}
}

func TestGuestPublicationScope(t *testing.T) {
	h, _ := personalHost(t)
	g, _, _, _ := seedGuestConnections(t, h)
	db := h.Storage.PG
	old := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 SELECT $1,tenant_id,app_id,type,'previous',$2,features,created_by,updated_at FROM workflows WHERE app_id=$3 AND version<>'draft' LIMIT 1`, old, strings.Replace(personalGraph, "Search", "Renamed", 1), h.app)
	read := func(conversation string) error {
		_, err := h.svc.Apps.GuestPublication(t.Context(), g, old, conversation)
		return err
	}
	if err := read(""); err != nil {
		t.Fatal(err)
	}
	if err := read(uuid.NewString()); !errors.Is(err, connection.ErrConversation) && !errors.Is(err, connection.ErrConfiguration) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `UPDATE workflows SET graph=$1 WHERE id=$2`, strings.Replace(personalGraph, "Find", "New permission", 1), old)
	if err := read(""); !errors.Is(err, connection.ErrRevisionChanged) {
		t.Fatal(err)
	}
}

func TestGuestConnectionTransactions(t *testing.T) {
	h, _ := personalHost(t)
	g, _, _, _ := seedGuestConnections(t, h)
	ctx := t.Context()
	s := h.svc.Apps
	pub, err := s.GuestPublication(ctx, g, "", "")
	if err != nil {
		t.Fatal(err)
	}
	input := connection.NewKey{Workflow: pub.Workflow, Provider: "org/demo/search", Sealed: "cipher", Approval: connection.Acceptance{Revision: uuid.NewString()}}
	if _, err = s.CreatePersonalKey(ctx, g, input); !errors.Is(err, connection.ErrRevisionChanged) {
		t.Fatal(err)
	}
	if page, err := s.PersonalConnections(ctx, g, connection.Query{Limit: 20}); err != nil || len(page.Data) != 2 {
		t.Fatal("did not roll back", page, err)
	}
	input.Approval.Revision = h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	type result struct {
		row connection.Summary
		err error
	}
	const count = 10
	results := make(chan result, count)
	for range count {
		go func() { row, e := s.CreatePersonalKey(ctx, g, input); results <- result{row, e} }()
	}
	names := map[string]string{}
	for range count {
		v := <-results
		if v.err != nil {
			t.Fatal(v.err)
		}
		names[v.row.Name] = v.row.ID
	}
	for i := range count {
		if names[fmt.Sprintf("API KEY %d", i+1)] == "" {
			t.Fatal("lost unique default", names)
		}
	}
	var n int
	if err = h.Storage.PG.QueryRow(ctx, `SELECT count(*) FROM end_user_connection_revision_acceptances WHERE end_user_id=$1 AND reason='approved'`, g.User).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	id := names["API KEY 1"]
	row, err := s.PersonalConnection(ctx, g, id)
	if err != nil {
		t.Fatal(err)
	}
	stale := row.Guard()
	_, err = s.UpdatePersonalConnection(ctx, g, stale, connection.Change{Sealed: "wrong", Approval: connection.Acceptance{Revision: uuid.NewString()}})
	if !errors.Is(err, connection.ErrRevisionChanged) {
		t.Fatal(err)
	}
	row, err = s.UpdatePersonalConnection(ctx, g, stale, connection.Change{Name: "updated", Touch: true})
	if err != nil || row.Info.Name != "updated" || row.Sealed != "cipher" || row.Revision != 2 {
		t.Fatal(row.Info, err)
	}
	if _, err = s.UpdatePersonalConnection(ctx, g, stale, connection.Change{Name: "other"}); !errors.Is(err, connection.ErrConflict) {
		t.Fatal(err)
	}
	if err = s.DeletePersonalConnection(ctx, g, stale); !errors.Is(err, connection.ErrConflict) {
		t.Fatal(err)
	}
	if err = s.DeletePersonalConnection(ctx, g, row.Guard()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.PersonalConnection(ctx, g, id); !errors.Is(err, connection.ErrNotFound) {
		t.Fatal(err)
	}
}

func (d *personalDaemon) CheckTool(_ context.Context, dispatch provider.Dispatch) (provider.CredentialCheck, error) {
	d.checks.Add(1)
	d.lastCheck.Store(&dispatch)
	if d.onCheck != nil {
		d.onCheck()
	}
	if dispatch.Credentials["access_token"] == "expired" {
		reason := "credential_expired"
		return provider.CredentialCheck{Status: "invalid", Reason: &reason}, nil
	}
	switch dispatch.Credentials["key"] {
	case "invalid":
		return provider.CredentialCheck{Status: "invalid"}, nil
	case "unavailable":
		return provider.CredentialCheck{}, errors.New("sensitive backend response")
	case "upgrade":
		d.upgraded.Store(true)
	case "unsupported":
		return provider.CredentialCheck{Status: "unsupported"}, nil
	}
	return provider.CredentialCheck{Status: "valid"}, nil
}

func TestWebPersonalKeyLifecycle(t *testing.T) {
	h, d := personalHost(t)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	create := func(key string, status int) obj {
		return h.web("POST", "connections", obj{"node_id": "a", "connection_revision": rev, "credentials": obj{"key": key}}, status)
	}
	for _, bad := range []obj{{}, {"node_id": "a", "connection_revision": rev, "credentials": obj{}}, {"node_id": "a", "connection_revision": rev, "credentials": obj{"key": "demo"}, "provider": "org/other/search"}} {
		if reply := h.web("POST", "connections", bad, 400); reply["code"] != "invalid_param" {
			t.Fatal(reply)
		}
	}
	if reply := create("****", 400); reply["code"] != "connection_credentials_invalid" || d.checks.Load() != 0 {
		t.Fatal(reply)
	}
	if reply := create("unavailable", 503); reply["code"] != "credential_check_unavailable" || strings.Contains(reply["message"].(string), "sensitive") {
		t.Fatal(reply)
	}
	if reply := create("invalid", 400); reply["code"] != "connection_credentials_invalid" {
		t.Fatal(reply)
	}
	first := create("my-first-key", 201)
	if first["name"] != "API KEY 1" || first["manual_revocation_required_on_expiry"] != true || len(first) != 11 {
		t.Fatal(first)
	}
	dispatch := d.lastCheck.Load()
	if dispatch.Tenant != h.Tenant || dispatch.ID.String() != "org/demo/search" || dispatch.Identifier != personalArtifact || dispatch.CredentialType != "api-key" || dispatch.User == h.Account || dispatch.User == "" {
		t.Fatal("wrong plugin identity")
	}
	id := first["id"].(string)
	path := "connections/" + id
	g := connection.Guest{Tenant: h.Tenant, App: h.app, User: dispatch.User}
	read := func() connection.Record {
		row, err := h.svc.Apps.PersonalConnection(t.Context(), g, id)
		if err != nil || row.Sealed == "" || strings.Contains(row.Sealed, "my-first-key") {
			t.Fatal(err)
		}
		return row
	}
	before := read()
	if reply := create("unsupported", 201); reply["name"] != "API KEY 2" {
		t.Fatal(reply)
	}
	for _, bad := range []obj{{}, {"name": nil}, {"name": ""}, {"credentials": obj{"key": "new"}}, {"name": "x", "credentials": nil}, {"connection_revision": rev}} {
		if reply := h.web("PATCH", path, bad, 400); reply["code"] != "invalid_param" {
			t.Fatal(reply)
		}
	}
	confirmed := h.web("GET", path+"/revision", nil, 200)["connection_revision"]
	update := func(key string, status int) obj {
		return h.web("PATCH", path, obj{"connection_revision": confirmed, "credentials": obj{"key": key}}, status)
	}
	update("new", 200)
	latest := read()
	if latest.Revision != 2 || latest.Sealed == before.Sealed {
		t.Fatal("replacement not saved")
	}
	if out := update("upgrade", 409); out["code"] != "connection_revision_changed" || read().Revision != 2 {
		t.Fatal(out)
	}
	checks := d.checks.Load()
	if out := update("do-not-send", 409); out["code"] != "connection_revision_changed" || d.checks.Load() != checks {
		t.Fatal("sent credentials before confirmation")
	}
	if out := h.web("PATCH", path, obj{"name": "renamed"}, 200); out["name"] != "renamed" || read().Sealed != latest.Sealed || d.checks.Load() != checks {
		t.Fatal(out)
	}
}

func (d *personalDaemon) RevokeOAuth(_ context.Context, dispatch provider.Dispatch, params provider.Credentials) (provider.CredentialCheck, error) {
	d.revocations.Add(1)
	if params["client_id"] != "demo" {
		return provider.CredentialCheck{}, errors.New("wrong client")
	}
	d.revoked.Store(&dispatch)
	return provider.CredentialCheck{Status: "failed"}, nil
}

func TestDisconnectOriginalOAuthGrant(t *testing.T) {
	h, d := personalHost(t)
	g, first, legacy, other := seedGuestConnections(t, h)
	db := h.Storage.PG
	drop := func(key string, status int) { h.web("DELETE", "connections/"+key, nil, status) }
	drop(other, 404)
	drop(first, 204)
	drop(first, 404)
	drop(legacy, 204)
	if d.revocations.Load() != 0 {
		t.Fatal("contacted provider without provenance")
	}
	const params = `{"client_id":"demo"}`
	client := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tool_oauth_tenant_clients(id,tenant_id,plugin_id,provider,enabled,encrypted_oauth_params) VALUES($1,$2,'org/demo','search',false,$3)`, client, g.Tenant, params)
	blob, err := h.svc.Personal.SealTenantString(t.Context(), g.Tenant, `{"refresh_token":"grant"}`)
	if err != nil {
		t.Fatal(err)
	}
	add := func(artifact, fingerprint string) string {
		id := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO end_user_connections(id,tenant_id,end_user_id,provider,credential_type,name,encrypted_credentials,status,oauth_client_source,oauth_client_id,oauth_client_configuration_id,oauth_client_fingerprint,oauth_plugin_unique_identifier)
  VALUES($1,$2,$3,'org/demo/search','oauth2','OAuth',$4,'connected','workspace','demo',$5,$6,$7)`, id, g.Tenant, g.User, blob, client, fingerprint, artifact)
		return id
	}
	fp := *connection.NewClient("workspace", client, params).Fingerprint
	d.upgraded.Store(true)
	drop(add(personalArtifact, "different"), 204)
	drop(add("org/other:1.0.0@a", fp), 204)
	if d.revocations.Load() != 0 {
		t.Fatal("used a different client or plugin")
	}
	id := add(personalArtifact, fp)
	drop(id, 204)
	h.web("GET", "connections/"+id, nil, 404)
	used := d.revoked.Load()
	if used == nil || used.Tenant != g.Tenant || used.User != g.User || used.ID.String() != "org/demo/search" || used.Identifier != personalArtifact || used.Credentials["refresh_token"] != "grant" || d.revocations.Load() != 1 {
		t.Fatal("did not revoke through the original client")
	}
}

func seedPersonalClient(t *testing.T, h *shared) connection.ClientRef {
	t.Helper()
	const params = `{"client_id":"demo"}`
	id, client := uuid.NewString(), "demo"
	pgtest.Exec(t, h.Storage.PG, `INSERT INTO tool_oauth_tenant_clients(id,tenant_id,plugin_id,provider,enabled,encrypted_oauth_params) VALUES($1,$2,'org/demo','search',true,$3)`, id, h.Tenant, params)
	return connection.ClientRef{Source: "workspace", Configuration: id, ClientID: &client, Fingerprint: *connection.NewClient("workspace", id, params).Fingerprint, Artifact: personalArtifact}
}

func TestGuestGrantTransactions(t *testing.T) {
	h, _ := personalHost(t)
	g, _, _, _ := seedGuestConnections(t, h)
	client := seedPersonalClient(t, h)
	ctx := t.Context()
	store := h.svc.Apps
	pub, err := store.GuestPublication(ctx, g, "", "")
	if err != nil {
		t.Fatal(err)
	}
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	a := connection.Attempt{Guest: g, Provider: "org/demo/search", Client: client, Callback: "https://web.example/api/connections/oauth/org/demo/search/callback", Digest: connection.StateDigest("state"),
		Revision: rev, Target: &connection.Reference{Node: "a", Revision: rev}, Workflow: pub.Workflow}
	approval := connection.Acceptance{Revision: rev}
	label, expiry := "alice@test.org", int64(1893456000)
	saved, err := store.CommitGuestGrant(ctx, a, connection.Grant{Sealed: "grant", Label: &label, Expires: &expiry}, approval)
	if err != nil || saved.Name != "AUTH 1" || *saved.AccountLabel != "al***@test.org" || *saved.Expires != expiry {
		t.Fatal(saved, err)
	}
	check := connection.OAuthCheck{Guard: connection.Guard{ID: saved.ID, Revision: 1}, Client: client, State: "connected", Provider: a.Provider}
	row, err := store.CheckGuestGrant(ctx, g, check)
	if err != nil || row.Revision != 1 || row.Sealed != "grant" || !row.ClientRef.SameCredentials(client) {
		t.Fatal(row.Info, err)
	}
	check.Refresh = connection.Grant{Sealed: "fresh"}
	row, err = store.CheckGuestGrant(ctx, g, check)
	if err != nil || row.Revision != 2 || row.Sealed != "fresh" || row.Info.Expires != nil || *row.Info.AccountLabel != "al***@test.org" {
		t.Fatal(row.Info, err)
	}
	if _, err = store.CheckGuestGrant(ctx, g, check); !errors.Is(err, connection.ErrConflict) {
		t.Fatal("stale refresh", err)
	}
	a.Target, a.Workflow, a.Guard = nil, "", &check.Guard
	if _, err = store.CommitGuestGrant(ctx, a, connection.Grant{Sealed: "old"}, approval); !errors.Is(err, connection.ErrConflict) {
		t.Fatal(err)
	}
	check.Guard = row.Guard()
	renewed, err := store.CommitGuestGrant(ctx, a, connection.Grant{Sealed: "renewed"}, approval)
	if err != nil || renewed.ID != saved.ID || renewed.AccountLabel != nil || renewed.Name != saved.Name {
		t.Fatal(renewed, err)
	}
	check.Guard.Revision = 3
	pgtest.Exec(t, h.Storage.PG, `UPDATE tool_oauth_tenant_clients SET encrypted_oauth_params='{}' WHERE id=$1`, client.Configuration)
	if _, err = store.CommitGuestGrant(ctx, a, connection.Grant{Sealed: "stale"}, approval); !errors.Is(err, connection.ErrReconnect) {
		t.Fatal(err)
	}
	if _, err = store.CheckGuestGrant(ctx, g, check); !errors.Is(err, connection.ErrReconnect) {
		t.Fatal(err)
	}
	row, err = store.PersonalConnection(ctx, g, saved.ID)
	if err != nil || row.Sealed != "renewed" || row.Revision != 3 {
		t.Fatal("rotated client mutated grant", err)
	}
}

func (d *personalDaemon) AuthorizationURL(_ context.Context, dispatch provider.Dispatch, redirect string, client provider.Credentials) (string, error) {
	if client["client_id"] != "demo" || !strings.HasSuffix(redirect, "/console/api/oauth/plugin/org/demo/search/tool/callback") {
		return "", errors.New("wrong client or redirect")
	}
	d.issued.Store(&dispatch)
	return "https://provider.example/auth?state=" + uuid.NewString(), nil
}

func (d *personalDaemon) ExchangeOAuth(_ context.Context, dispatch provider.Dispatch, redirect string, client provider.Credentials, query string) (provider.OAuthGrant, error) {
	d.exchanged.Store(&dispatch)
	d.exchanges.Add(1)
	if d.changedDuringExchange.Load() {
		d.upgraded.Store(true)
	}
	values, _ := url.ParseQuery(query)
	if values.Get("code") != "example" || client["client_id"] != "demo" || !strings.HasSuffix(redirect, "/console/api/oauth/plugin/org/demo/search/tool/callback") {
		return provider.OAuthGrant{}, errors.New("exchange failed")
	}
	return provider.OAuthGrant{Credentials: provider.Credentials{"access_token": "synthetic", "refresh_token": "offline"}, ExpiresAt: 1893456000, Metadata: obj{"email": "alice@example.com", "name": "undisclosed", "extra": "private"}}, nil
}

func TestPersonalOAuthRoundTrip(t *testing.T) {
	h, d := personalHost(t)
	seedPersonalClient(t, h)
	g, _, _, _ := seedGuestConnections(t, h)
	ctx := t.Context()
	svc := h.svc
	start := func(id string) (string, string) {
		t.Helper()
		path := "parameters"
		if id != "" {
			path = "connections/" + id + "/revision"
		}
		ref := connection.Reference{Revision: h.web("GET", path, nil, 200)["connection_revision"].(string), Node: "a"}
		started, err := svc.BeginGuestOAuth(ctx, g, apps.GuestOAuthRequest{Ref: ref, Connection: id, CallbackBase: "https://web.example/api/connections/oauth"})
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(started.AuthorizationURL)
		if err != nil || u.Query().Get("state") == "" {
			t.Fatal(err)
		}
		return started.ContextID, u.RawQuery + "&code=example"
	}
	const providerName = "org/demo/search"
	finish := func(key, query string) (connection.Summary, error) {
		return svc.CompleteGuestOAuth(ctx, providerName, key, query)
	}
	for _, suffix := range []string{"&error=denied", "&state=duplicate"} {
		key, query := start("")
		if _, err := finish(key, query+suffix); !errors.Is(err, connection.ErrOAuth) {
			t.Fatal(err)
		}
		if _, err := finish(key, query); !errors.Is(err, connection.ErrOAuth) {
			t.Fatal("reused rejected state", err)
		}
	}
	cookie, _ := start("")
	if _, err := finish(cookie, "state=other&code=example"); !errors.Is(err, connection.ErrOAuth) || d.exchanges.Load() != 0 {
		t.Fatal("wrong state exposed grant", err)
	}
	d.upgraded.Store(true)
	cookie, query := start("")
	d.upgraded.Store(false)
	saved, err := finish(cookie, query)
	if err != nil || saved.Kind != "oauth2" || saved.Name != "AUTH 1" || *saved.AccountLabel != "al***@example.com" || *saved.Expires != 1893456000 {
		t.Fatal(saved, err)
	}
	if d.exchanged.Load().Identifier != personalArtifact+"1" || d.exchanged.Load().User != g.User || d.exchanged.Load().Tenant != g.Tenant {
		t.Fatal("exchanged with upgraded artifact")
	}
	if _, err = finish(cookie, query); !errors.Is(err, connection.ErrOAuth) {
		t.Fatal("replayed", err)
	}
	cookie, query = start(saved.ID)
	renewed, err := finish(cookie, query)
	if err != nil || renewed.ID != saved.ID || renewed.Name != saved.Name || d.exchanged.Load().Identifier != personalArtifact {
		t.Fatal(renewed, err)
	}
	cookie, query = start(saved.ID)
	if _, err = svc.EditPersonalConnection(ctx, g, saved.ID, apps.KeyInput{Name: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err = finish(cookie, query); !errors.Is(err, connection.ErrConflict) || d.exchanges.Load() != 2 {
		t.Fatal("stale reauthorization", err)
	}
	cookie, query = start("")
	d.changedDuringExchange.Store(true)
	if _, err = finish(cookie, query); !errors.Is(err, connection.ErrRevisionChanged) {
		t.Fatal("exchange ignored upgrade", err)
	}
	page, err := svc.Apps.PersonalConnections(ctx, g, connection.Query{Limit: 20})
	if err != nil || len(page.Data) != 3 {
		t.Fatal("external call race created a record", err)
	}
}

func TestWebOAuthCallbackHosts(t *testing.T) {
	h, d := personalHost(t)
	seedPersonalClient(t, h)
	h.Auth.Config.AppWebURL = "https://share.example/apps"
	h.Auth.Config.ConsoleAPIURL = "https://console.example"
	h.Auth.Config.TrustedProxyCIDRs = "127.0.0.1/32"
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	h.guest.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	type callbackResponse struct {
		header  http.Header
		cookies []*http.Cookie
		body    []byte
	}
	request := func(host, path string, input obj, cookie *http.Cookie, status int) callbackResponse {
		t.Helper()
		method := "GET"
		if input != nil {
			method = "POST"
		}
		data, _ := json.Marshal(input)
		req, err := http.NewRequestWithContext(t.Context(), method, h.URL+path, strings.NewReader(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		req.Header.Set("X-Forwarded-Proto", "https")
		if input != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-App-Code", h.code)
			req.Header.Set("X-App-Passport", h.token)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := h.guest.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%d want %d: %.200s %v", res.StatusCode, status, body, err)
		}
		return callbackResponse{header: res.Header, cookies: res.Cookies(), body: body}
	}
	flow := func(path string, body obj) string {
		t.Helper()
		start := request("web.example", path, body, nil, 200)
		var out obj
		if json.Unmarshal(start.body, &out) != nil || len(out) != 1 || len(start.cookies) != 1 {
			t.Fatal(string(start.body))
		}
		cookie := start.cookies[0]
		if !cookie.Secure || !cookie.HttpOnly || cookie.Name != "context_id" || !strings.HasPrefix(cookie.Value, "end-user.") || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge != 300 {
			t.Fatal("cookie attributes")
		}
		u, err := url.Parse(out["authorization_url"].(string))
		if err != nil {
			t.Fatal(err)
		}
		query := "?" + u.RawQuery + "&code=example&scope=files%2Fread+write"
		dest := "/api/connections/oauth/org/demo/search/callback" + query
		hop := request("console.example", "/console/api/oauth/plugin/org/demo/search/tool/callback"+query, nil, nil, 302)
		if hop.header.Get("Location") != "https://web.example"+dest || len(hop.cookies) != 0 {
			t.Fatal(hop.header)
		}
		request("web.example", dest, nil, nil, 400)
		done := request("web.example", dest, nil, cookie, 302)
		for _, res := range []callbackResponse{hop, done} {
			if res.header.Get("Cache-Control") != "no-store" || res.header.Get("Referrer-Policy") != "no-referrer" {
				t.Fatal(res.header)
			}
		}
		id, ok := strings.CutPrefix(done.header.Get("Location"), "https://share.example/apps/oauth-callback?connection_id=")
		if !ok || uuid.Validate(id) != nil || len(done.cookies) != 1 || done.cookies[0].MaxAge >= 0 {
			t.Fatal(done.header)
		}
		request("web.example", dest, nil, cookie, 400)
		return id
	}
	id := flow("/api/connections/oauth/authorization-url", obj{"connection_revision": rev, "node_id": "b", "name": "Example"})
	item := h.web("GET", "connections/"+id, nil, 200)
	if item["name"] != "Example" || item["account_label"] != "al***@example.com" {
		t.Fatal(item)
	}
	next := h.web("GET", "connections/"+id+"/revision", nil, 200)
	if got := flow("/api/connections/"+id+"/reauthorize", next); got != id || d.exchanges.Load() != 2 {
		t.Fatal("renewal created duplicate")
	}
}

func guestConversation(t *testing.T, h *shared, visitor string) string {
	id := uuid.NewString()
	pgtest.Exec(t, h.Storage.PG, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,invoke_from,from_end_user_id)
 VALUES($1,$2,'advanced-chat','Guest','{}','normal','api','web-app',$3)`, id, h.app, visitor)
	return id
}

func TestGuestChoiceTransactions(t *testing.T) {
	h, _ := personalHost(t)
	g, first, _, other := seedGuestConnections(t, h)
	db := h.Storage.PG
	pgtest.Exec(t, db, `UPDATE apps SET mode='advanced-chat' WHERE id=$1`, g.App)
	session := guestConversation(t, h, g.User)
	independent := guestConversation(t, h, g.User)
	foreign := guestConversation(t, h, uuid.NewString())
	s, ctx := h.svc.Apps, t.Context()
	pub, err := s.GuestPublication(ctx, g, "", session)
	if err != nil {
		t.Fatal(err)
	}
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	records, err := s.GuestRecords(ctx, g, []string{first, other})
	if err != nil || len(records) != 1 || records[first].Sealed != "" {
		t.Fatal("wrong credentials projection", err)
	}
	selected := connection.Selection{Conversation: session, Workflow: pub.Workflow, Approval: connection.Approval(rev, rev),
		Chosen: []connection.Choice{{Node: "a", Provider: "org/demo/search", Guard: records[first].Guard()}}}
	if err = s.ReplaceGuestChoices(ctx, g, selected); err != nil {
		t.Fatal(err)
	}
	assert := func(conversation, expected string) {
		t.Helper()
		got, err := s.GuestChoices(ctx, g, conversation)
		if err != nil || got["a"] != expected || expected == "" && len(got) != 0 {
			t.Fatal(got, err)
		}
	}
	assert("", first)
	assert(session, first)
	assert(independent, "")
	if _, err = s.GuestChoices(ctx, g, foreign); !errors.Is(err, connection.ErrConversation) {
		t.Fatal(err)
	}
	accepted, err := s.GuestApprovals(ctx, g)
	if err != nil || len(accepted) != 1 || len(accepted[0].Requirements) != 1 {
		t.Fatal(err, accepted)
	}
	clear := selected
	clear.Chosen = nil
	clear.Conversation = independent
	if err = s.ReplaceGuestChoices(ctx, g, clear); err != nil {
		t.Fatal(err)
	}
	assert("", "")
	assert(session, first)
	assert(independent, "")
	selected.Chosen[0].Guard.Revision++
	if err = s.ReplaceGuestChoices(ctx, g, selected); !errors.Is(err, connection.ErrConflict) {
		t.Fatal(err)
	}
	seedPersonalClient(t, h)
	if err = s.ReplaceGuestChoices(ctx, g, clear); !errors.Is(err, connection.ErrRevisionChanged) {
		t.Fatal("client enabled without confirmation", err)
	}
	assert("", "")
	assert(session, first)
	if err = s.DeletePersonalConnection(ctx, g, records[first].Guard()); err != nil {
		t.Fatal(err)
	}
	assert(session, "")
}

func TestWebGuestConfiguration(t *testing.T) {
	h, d := personalHost(t)
	g, first, oldOAuth, other := seedGuestConnections(t, h)
	db := h.Storage.PG
	pgtest.Exec(t, db, `UPDATE apps SET mode='advanced-chat' WHERE id=$1`, g.App)
	session := guestConversation(t, h, g.User)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	get := func(suffix string) obj { return h.web("GET", "connections/configuration"+suffix, nil, 200) }
	save := func(choices obj, status int) obj {
		return h.web("PUT", "connections/configuration", obj{"connection_revision": rev, "connections": choices, "conversation_id": session}, status)
	}
	if v := get(""); len(v["connections"].(obj)) != 0 || v["reauthorization_required"] != true {
		t.Fatal(v)
	}
	save(obj{"b": first}, 400)
	save(obj{"a": other}, 404)
	save(obj{"a": oldOAuth}, 409)
	for _, v := range []obj{save(obj{"a": first}, 200), get(""), get("?conversation_id=" + session)} {
		selected := v["connections"].(obj)
		if len(selected) != 1 || selected["a"].(obj)["id"] != first || v["reauthorization_required"] != false {
			t.Fatal(v)
		}
	}
	if v := get("?conversation_id=" + guestConversation(t, h, g.User)); len(v["connections"].(obj)) != 0 {
		t.Fatal(v)
	}
	pgtest.Exec(t, db, `UPDATE end_user_connections SET status='invalid' WHERE id=$1`, first)
	if v := get(""); v["connections"].(obj)["a"].(obj)["credential_status"] != "invalid" || d.checks.Load() != 0 {
		t.Fatal(v)
	}
	d.upgraded.Store(true)
	if v := get(""); v["reauthorization_required"] != true {
		t.Fatal(v)
	}
	save(obj{"a": first}, 409)
	d.upgraded.Store(false)
	save(obj{"a": nil}, 200)
	for _, suffix := range []string{"", "?conversation_id=" + session} {
		if v := get(suffix); len(v["connections"].(obj)) != 0 {
			t.Fatal(v)
		}
	}
	h.Auth.Config.AnonymousEndUserAuth = false
	save(obj{"a": first}, 401)
	get("")
}

func TestWebPreflight(t *testing.T) {
	h, d := personalHost(t)
	g, first, oauth, other := seedGuestConnections(t, h)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"]
	check := func(choices obj, status int) obj {
		t.Helper()
		return h.web("POST", "connections/preflight", obj{"connection_revision": rev, "connections": choices}, status)
	}
	item := func(choices obj, state any) obj {
		t.Helper()
		v := check(choices, 200)
		rows := v["connections"].([]any)
		if v["ready"] != (state == "connected") || v["connection_revision"] != rev || len(rows) != 1 || len(v) != 3 {
			t.Fatal(v)
		}
		node := rows[0].(obj)
		if len(node) != 4 || node["node_id"] != "a" || node["status"] != state {
			t.Fatal(node, state)
		}
		return node
	}
	for _, c := range []obj{{}, {"a": nil}, {"a": other}, {"a": uuid.NewString()}} {
		if r := item(c, "disconnected"); r["connection_id"] != nil || r["check"] != nil {
			t.Fatal(r)
		}
	}
	if r := item(obj{"a": oauth}, "reconnect_required"); r["connection_id"] != oauth || r["check"] != nil {
		t.Fatal(r)
	}
	check(obj{"b": first}, 400)
	check(obj{"a": "not-a-uuid"}, 400)
	if d.checks.Load() != 0 {
		t.Fatal("checked a missing or mismatched grant")
	}
	if v := h.web("GET", "connections/configuration", nil, 200); v["reauthorization_required"] != false || len(v["connections"].(obj)) != 0 {
		t.Fatal(v)
	}
	id := h.web("POST", "connections", obj{"connection_revision": rev, "node_id": "a", "credentials": obj{"key": "valid"}}, 201)["id"].(string)
	h.web("PUT", "connections/configuration", obj{"connection_revision": rev, "connections": obj{"a": first}}, 200)
	item(obj{}, "disconnected")
	for _, tc := range []struct {
		key, status string
		state       any
		stored      string
	}{
		{"valid", "valid", "connected", "connected"}, {"unsupported", "unsupported", "connected", "connected"},
		{"unavailable", "temporarily_unavailable", nil, "connected"}, {"invalid", "invalid", "invalid", "invalid"},
		{"unsupported", "unsupported", "invalid", "invalid"}, {"valid", "valid", "connected", "connected"},
	} {
		sealed, err := h.svc.Personal.SealTenantString(t.Context(), g.Tenant, fmt.Sprintf(`{"key":"%s"}`, tc.key))
		if err != nil {
			t.Fatal(err)
		}
		pgtest.Exec(t, h.Storage.PG, `UPDATE end_user_connections SET encrypted_credentials=$1,revision=revision+1 WHERE id=$2`, sealed, id)
		node := item(obj{"a": id}, tc.state)
		result := node["check"].(obj)
		if node["connection_id"] != id || result["status"] != tc.status || len(result) != 4 || result["checked_at"].(float64) <= 0 {
			t.Fatal(node)
		}
		if tc.key == "unavailable" && (result["retryable"] != true || result["reason_code"] != "provider_unavailable") {
			t.Fatal(result)
		}
		row, err := h.svc.Apps.PersonalConnection(t.Context(), g, id)
		if err != nil || row.Info.Status != tc.stored {
			t.Fatal(err, row.Info)
		}
	}
	if v := h.web("GET", "connections/configuration", nil, 200); v["connections"].(obj)["a"].(obj)["id"] != first {
		t.Fatal("preflight silently replaced defaults")
	}
	d.onCheck = func() {
		pgtest.Exec(t, h.Storage.PG, `UPDATE end_user_connections SET revision=revision+1 WHERE id=$1`, id)
	}
	if r := check(obj{"a": id}, 409); r["code"] != "connection_conflict" {
		t.Fatal(r)
	}
	h.Auth.Config.AnonymousEndUserAuth = false
	check(obj{}, 401)
	check(obj{"a": id}, 401)
}

func TestPreflightWithoutPersonalTools(t *testing.T) {
	h := shareHost(t, `{"nodes":[{"id":"s","data":{"type":"start","variables":[]}}],"edges":[]}`)
	h.Auth.Config.AnonymousEndUserAuth = false
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"]
	v := h.web("POST", "connections/preflight", obj{"connection_revision": rev, "connections": obj{}}, 200)
	if v["ready"] != true || len(v["connections"].([]any)) != 0 {
		t.Fatal(v)
	}
}

func (d *personalDaemon) RefreshOAuth(_ context.Context, dispatch provider.Dispatch, redirect string, client provider.Credentials) (provider.OAuthGrant, error) {
	d.refreshes.Add(1)
	var empty provider.OAuthGrant
	if dispatch.Credentials["refresh_token"] != "offline" || client["client_id"] != "demo" || dispatch.Identifier != personalArtifact || dispatch.CredentialType != "oauth2" || redirect == "" {
		return empty, errors.New("unexpected refresh context")
	}
	switch d.refreshMode {
	case "unsupported":
		return empty, &provider.PluginError{Kind: "NotImplementedError"}
	case "down":
		return empty, errors.New("daemon disconnected")
	case "expired":
		return provider.OAuthGrant{Credentials: provider.Credentials{"access_token": "expired-again"}, ExpiresAt: 1}, nil
	}
	return provider.OAuthGrant{Credentials: provider.Credentials{"access_token": "fresh"}, ExpiresAt: 1999999999}, nil
}

func TestPreflightRefresh(t *testing.T) {
	h, d := personalHost(t)
	g, _, _, _ := seedGuestConnections(t, h)
	c := seedPersonalClient(t, h)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	pub, err := h.svc.Apps.GuestPublication(t.Context(), g, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		expired      bool
		mode, status string
		state        any
		n            int32
	}{
		{true, "", "valid", "connected", 1}, {false, "", "valid", "connected", 2}, {true, "unsupported", "invalid", "invalid", 0},
		{true, "down", "temporarily_unavailable", nil, 0}, {true, "expired", "invalid", "invalid", 0},
	} {
		d.refreshMode = tc.mode
		d.checks.Store(0)
		sealed, err := h.svc.Personal.SealTenantString(t.Context(), g.Tenant, `{"access_token":"expired","refresh_token":"offline"}`)
		if err != nil {
			t.Fatal(err)
		}
		a := connection.Attempt{Guest: g, Client: c, Provider: "org/demo/search", Callback: "https://web.example/api/connections/oauth/org/demo/search/callback", Digest: connection.StateDigest("state"), Workflow: pub.Workflow, Revision: rev, Target: &connection.Reference{Node: "a", Revision: rev}}
		exp, label := int64(1999999999), "abc@example.com"
		if tc.expired {
			exp = 1
		}
		saved, err := h.svc.Apps.CommitGuestGrant(t.Context(), a, connection.Grant{Sealed: sealed, Label: &label, Expires: &exp}, connection.Acceptance{Revision: rev})
		if err != nil {
			t.Fatal(err)
		}
		view := h.web("POST", "connections/preflight", obj{"connection_revision": rev, "connections": obj{"a": saved.ID}}, 200)
		v := view["connections"].([]any)[0].(obj)
		if v["status"] != tc.state || v["check"].(obj)["status"] != tc.status || d.checks.Load() != tc.n || int(d.refreshes.Load()) != i+1 {
			t.Fatal(tc, v, d.checks.Load(), d.refreshes.Load())
		}
		row, err := h.svc.Apps.PersonalConnection(t.Context(), g, saved.ID)
		if err != nil || row.Artifact != personalArtifact || row.Info.AccountLabel == nil || *row.Info.AccountLabel != *saved.AccountLabel {
			t.Fatal(err, row.Info)
		}
		if tc.mode == "" {
			last := d.lastCheck.Load()
			if last.User != g.User || last.Credentials["access_token"] != "fresh" || last.Credentials["refresh_token"] != "offline" || row.Revision != 2 || row.Sealed == sealed {
				t.Fatal("rotated grant lost credentials or revision")
			}
			if *row.Info.Expires != 1999999999 {
				t.Fatal(row.Info)
			}
		}
	}
}

func TestPreflightSharedKey(t *testing.T) {
	graph := strings.Replace(personalGraph, `"credential_source":"reuse_node","reuse_node_id":"a"`, `"credential_source":"end_user","end_user_auth":{"allowed_credential_types":["api-key"],"purpose":"Read"}`, 1)
	h := shareHost(t, graph)
	h.Auth.Config.AnonymousEndUserAuth = true
	d := &personalDaemon{Daemon: h.svc.Personal.Daemon}
	h.svc.Personal.Daemon = d
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"]
	id := h.web("POST", "connections", obj{"connection_revision": rev, "node_id": "a", "credentials": obj{"key": "valid"}}, 201)["id"]
	before := d.checks.Load()
	v := h.web("POST", "connections/preflight", obj{"connection_revision": rev, "connections": obj{"a": id, "b": id}}, 200)
	if v["ready"] != true || len(v["connections"].([]any)) != 2 || d.checks.Load() != before+1 {
		t.Fatal(v, d.checks.Load())
	}
}

func TestGuestExecutionAuthorization(t *testing.T) {
	h, d := personalHost(t)
	g, _, _, other := seedGuestConnections(t, h)
	ctx, db := t.Context(), h.Storage.PG
	pgtest.Exec(t, db, `UPDATE apps SET mode='advanced-chat' WHERE id=$1`, g.App)
	session := guestConversation(t, h, g.User)
	rev := h.web("GET", "parameters", nil, 200)["connection_revision"].(string)
	id := h.web("POST", "connections", obj{"connection_revision": rev, "node_id": "a", "credentials": obj{"key": "only-the-guest"}}, 201)["id"].(string)
	h.web("PUT", "connections/configuration", obj{"connection_revision": rev, "connections": obj{"a": id}, "conversation_id": session}, 200)
	pub, err := h.svc.Apps.GuestPublication(ctx, g, "", session)
	if err != nil {
		t.Fatal(err)
	}
	run := func(conversation, raw string, want error) *connection.Execution {
		t.Helper()
		in := connection.RunInput{Revision: &rev}
		if raw != "" {
			in.Connections = json.RawMessage(raw)
		}
		e, err := h.svc.PrepareGuestRun(ctx, g, pub.Workflow, conversation, true, in)
		if !errors.Is(err, want) {
			t.Fatal(raw, err, want)
		}
		return e
	}
	run("", "", connection.ErrRequired)
	run(session, `null`, connection.ErrRequired)
	run(session, `{}`, connection.ErrRequired)
	run(session, `{"a":null}`, connection.ErrRequired)
	run(session, `{"a":"`+other+`"}`, connection.ErrNotFound)
	run(session, `[]`, connection.ErrPayload)
	run(session, `{"a":false}`, connection.ErrPayload)
	exec := run(session, "", nil)
	if !exec.ValidFor(g, pub.Workflow) || exec.Selections[0].ID != id {
		t.Fatal(exec)
	}
	raw, _ := json.Marshal(exec)
	if strings.Contains(string(raw), "only-the-guest") || strings.Contains(string(raw), "DEBUG") {
		t.Fatal("credential serialized")
	}
	if _, _, err := h.svc.ResolveGuestTool(ctx, *exec, personalGraph, "b", "find"); !errors.Is(err, connection.ErrConfiguration) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `UPDATE end_user_connections SET last_active_at='2000-01-01' WHERE id=$1`, id)
	before, err := h.svc.Apps.PersonalConnection(ctx, g, id)
	if err != nil {
		t.Fatal(err)
	}
	count := d.checks.Load()
	call, use, err := h.svc.ResolveGuestTool(ctx, *exec, personalGraph, "b", "read")
	if err != nil || call.Identifier != personalArtifact || call.User != g.User || call.Credentials["key"] != "only-the-guest" || call.Tool != "read" || call.CredentialID != "" || d.checks.Load() != count+1 {
		t.Fatal("guest tool not bound", err)
	}
	resolved, err := h.svc.Apps.PersonalConnection(ctx, g, id)
	if err != nil || resolved.Info.Active != before.Info.Active {
		t.Fatal("activity moved without invocation", err)
	}
	for range 2 {
		if err = use(ctx); err != nil {
			t.Fatal(err)
		}
	}
	after, err := h.svc.Apps.PersonalConnection(ctx, g, id)
	if err != nil || before.Revision != after.Revision || before.Info.Active >= after.Info.Active || before.Info.Updated != after.Info.Updated {
		t.Fatal("activity changed credential state", err)
	}
	pgtest.Exec(t, db, `UPDATE end_user_connections SET revision=revision+1 WHERE id=$1`, id)
	if err = use(ctx); !errors.Is(err, connection.ErrConflict) {
		t.Fatal("stale tool permit", err)
	}
	d.upgraded.Store(true)
	if _, _, err = h.svc.ResolveGuestTool(ctx, *exec, personalGraph, "a", "find"); !errors.Is(err, connection.ErrRevisionChanged) {
		t.Fatal(err)
	}
}
