package knowledge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type object = map[string]any
type fixture struct {
	*consoletest.Console
	svc *usecase.Service
}

func setup(t *testing.T) *fixture {
	t.Helper()
	c := consoletest.New(t, config.Config{})
	s := knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	c.Start()
	c.Login()
	return &fixture{c, s}
}
func (c *fixture) call(key, method, path string, body any, want int) object {
	c.T.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		c.T.Fatal(err)
	}
	return c.send(key, method, path, "application/json", bytes.NewReader(b), want)
}
func (c *fixture) send(key, method, path, media string, body io.Reader, want int) object {
	c.T.Helper()
	req, err := http.NewRequestWithContext(c.T.Context(), method, c.URL+"/v1/datasets"+path, body)
	if err != nil {
		c.T.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", media)
	res, err := c.Client.Do(req)
	if err != nil {
		c.T.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" {
		c.T.Fatalf("%s %s status=%d want %d: %s %v", method, path, res.StatusCode, want, b, err)
	}
	if want == 204 {
		if len(b) != 0 {
			c.T.Fatal("unexpected response", string(b))
		}
		return nil
	}
	var out object
	if err := json.Unmarshal(b, &out); err != nil {
		c.T.Fatal(err, string(b))
	}
	return out
}
func (c *fixture) key() string {
	c.T.Helper()
	return c.JSON("POST", "datasets/api-keys", object{}, 200)["token"].(string)
}
func TestDatasetScopeAndPermissions(t *testing.T) {
	c := setup(t)
	db := c.Storage.PG
	c.call("", "GET", "", nil, 401)
	c.JSON("POST", "datasets/api-keys", object{"dataset_ids": nil}, 400)
	c.JSON("POST", "datasets/api-keys", nil, 400)
	global := c.key()
	rec := c.call(global, "POST", "", object{"name": "旧文档", "indexing_technique": "economy", "retrieval_model": object{"search_method": "keyword_search", "top_k": 5, "score_threshold_enabled": true, "score_threshold": 0.65}}, 200)
	id := rec["id"].(string)
	// Partial legacy rows sometimes contain a blank method. New writes use
	// an explicit supported method. Read-time normalization must not persist.
	pgtest.Exec(t, db, `UPDATE datasets SET retrieval_model=jsonb_set(retrieval_model,'{search_method}','""') WHERE id=$1`, id)
	if rec["maintainer"] != c.Account || rec["permission"] != "only_me" || rec["retrieval_model_dict"].(object)["search_method"] != "keyword_search" {
		t.Fatal(rec)
	}
	if _, found := rec["permission_keys"]; found {
		t.Fatal("console metadata exposed")
	}
	if _, found := rec["keyword_number"]; found {
		t.Fatal("console setting exposed")
	}
	c.JSON("POST", "datasets", object{"name": "旧文档"}, 409)
	visible := c.JSON("POST", "datasets", object{"name": "全员", "permission": "all_team_members"}, 201)["id"].(string)
	item := "datasets/" + id
	scoped := c.JSON("POST", item+"/api-keys", nil, 201)["token"].(string)
	c.call(scoped, "GET", "", nil, 403)
	c.call(scoped, "GET", "/"+visible, nil, 403)
	c.call(scoped, "GET", "/"+id, nil, 200)
	c.JSON("POST", item+"/api-keys/disable", nil, 200)
	c.call(global, "GET", "/"+id, nil, 403)
	c.JSON("POST", item+"/api-keys/enable", nil, 200)
	c.call(scoped, "PATCH", "/"+id, object{"name": "改名"}, 200)
	var original string
	if err := db.QueryRow(t.Context(), "SELECT retrieval_model->>'search_method' FROM datasets WHERE id=$1", id).Scan(&original); err != nil || original != "" {
		t.Fatal("stored retrieval settings overwritten", err)
	}
	detail := c.JSON("GET", item, nil, 200)
	if detail["name"] != "改名" || len(detail["permission_keys"].([]any)) == 0 || detail["retrieval_model_dict"].(object)["top_k"] != 5.0 {
		t.Fatal(detail)
	}
	other := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO accounts(id,name,email) VALUES($1,'Member','other@host.test')", other)
	pgtest.Exec(t, db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'editor')", c.Tenant, other)
	pgtest.Exec(t, db, "UPDATE datasets SET maintainer=$2 WHERE id=$1", id, other)
	if page := c.JSON("GET", "datasets", nil, 200); page["total"] != 1.0 {
		t.Fatal(page)
	}
	if page := c.JSON("GET", "datasets?include_all=true&limit=1", nil, 200); page["total"] != 2.0 || page["has_more"] != true {
		t.Fatal(page)
	}
	role := func(role string) {
		pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role=$1 WHERE account_id=$2", role, c.Account)
	}
	role("admin")
	c.JSON("GET", item, nil, 403)
	role("normal")
	c.JSON("GET", "datasets/"+visible, nil, 200)
	c.JSON("PATCH", "datasets/"+visible, object{"description": "deny"}, 403)
	c.JSON("POST", "datasets/api-keys", object{}, 403)
	role("owner")
	members := func(account string) object {
		return object{"permission": "partial_members", "partial_member_list": []object{{"user_id": account}}}
	}
	c.JSON("PATCH", item, members(uuid.NewString()), 400)
	if c.JSON("GET", item, nil, 200)["permission"] != "only_me" {
		t.Fatal("partial write")
	}
	c.JSON("PATCH", item, members(c.Account), 200)
	role("dataset_operator")
	if got := c.JSON("GET", "datasets", nil, 200); got["total"] != 1.0 || got["data"].([]any)[0].(object)["id"] != id {
		t.Fatal(got)
	}
	c.JSON("PATCH", item, members(other), 400)
	c.JSON("PATCH", item, object{"permission": "all_team_members"}, 403)
	c.JSON("PATCH", item, object{"description": "allowed"}, 200)
	c.JSON("POST", item+"/api-keys", nil, 403)
	role("owner")
	if got := c.JSON("GET", item+"/permission-part-users", nil, 200)["data"].([]any); len(got) != 1 || got[0] != c.Account {
		t.Fatal(got)
	}
	key := c.JSON("POST", "datasets/api-keys", object{"dataset_ids": []string{id, visible}}, 200)["token"].(string)
	keys := c.JSON("GET", item+"/api-keys", nil, 200)["data"].([]any)
	if len(keys) != 1 || !strings.Contains(keys[0].(object)["token"].(string), "...") {
		t.Fatal("key scope or masking")
	}
	c.JSON("DELETE", item, nil, 204)
	c.call(scoped, "GET", "/"+visible, nil, 401)
	c.call(key, "GET", "/"+visible, nil, 200)
	c.call(key, "GET", "", nil, 403)
	c.call(global, "GET", "/"+id, nil, 404)
	c.call(global, "DELETE", "/"+visible, nil, 204)
	c.call(key, "GET", "", nil, 401)
}

type policies struct {
	commercial.CommunityPorts
	allowed string
}

func (p policies) DatasetWhitelist(context.Context, string, string) (commercial.Whitelist, error) {
	return commercial.Whitelist{IDs: []string{p.allowed}}, nil
}
func (p policies) Permissions(context.Context, string, string, commercial.Resources) (commercial.Permissions, error) {
	return commercial.Permissions{Workspace: commercial.PermissionSet{Keys: []string{"dataset.create_and_management"}}, Dataset: commercial.ResourcePermissions{Default: []string{"dataset.acl.preview", "dataset.acl.edit"}}}, nil
}
func (p policies) CheckAccess(_ context.Context, tenant, actor, scene, kind, id string) (bool, error) {
	return tenant != "" && actor != "" && kind == "dataset" && scene == "dataset_readonly" && id == p.allowed, nil
}
func TestDatasetListGrants(t *testing.T) {
	c := consoletest.New(t, config.Config{})
	f := &fixture{Console: c}
	allowed, hidden := uuid.NewString(), uuid.NewString()
	c.Auth.Enterprise = policies{allowed: allowed}
	f.svc = knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{})
	c.Start()
	c.Login()
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO datasets(id,tenant_id,name,created_by,maintainer) VALUES ($1,$2,'a',$3,$3),($4,$2,'b',$3,$3)", allowed, c.Tenant, c.Account, hidden)
	rid := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by) VALUES($1,$2,'key','track','sk-restricted',$3)", rid, c.Tenant, c.Account)
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,dataset_id) VALUES(uuid_generate_v4(),$1,'knowledge',$2)", rid, hidden)
	if page := f.call("sk-restricted", "GET", "", nil, 200); page["total"] != 1.0 || page["data"].([]any)[0].(object)["id"] != hidden {
		t.Fatal(page)
	}
	f.call("sk-restricted", "POST", "", object{"name": "denied"}, 403)
	f.call("sk-restricted", "GET", "/"+allowed, nil, 403)
	c.Auth.Config.RBACEnabled = true
	if page := c.JSON("GET", "datasets?include_all=true", nil, 200); page["total"] != 1.0 || page["data"].([]any)[0].(object)["id"] != allowed {
		t.Fatal(page)
	}
	if page := c.JSON("GET", "datasets?ids="+hidden, nil, 200); page["total"] != 0.0 {
		t.Fatal(page)
	}
	c.JSON("GET", "datasets/"+hidden, nil, 403)
	c.JSON("PATCH", "datasets/"+allowed, object{"name": "denied"}, 403)
	c.JSON("GET", "datasets/"+allowed, nil, 200)
}
