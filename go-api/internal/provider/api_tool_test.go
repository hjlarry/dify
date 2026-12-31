package provider_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

const apiToolPath = ws + "tool-provider/api/"
const lookupDoc = `{"openapi":"3.1.0","info":{"description":"Search"},"servers":[{"url":"https://api.example.net"}],"paths":{"/lookup":{"get":{"operationId":"lookup","parameters":[{"name":"term","in":"query","schema":{"type":"string"}}]}}}}`

func TestCustomAPIManagement(t *testing.T) {
	var s *usecase.Service
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { t.Error(call.Path); http.NotFound(w, r) })
	c := serveConfigured(t, d, func(svc *usecase.Service) { s = svc })
	c.Login()
	const secret = "secret-value-example"
	s.FetchAPISchema = func(ctx context.Context, remote string) (string, error) {
		if remote == "https://schema.example.net/tools" {
			return lookupDoc, nil
		}
		return "invalid", nil
	}
	const base = apiToolPath
	if got := c.JSON("GET", base+"remote?url=https://schema.example.net/tools", nil, 200); got["schema"] != lookupDoc {
		t.Fatal("wrong remote schema")
	}
	c.JSON("GET", base+"remote?url=https://schema.example.net/bad", nil, 400)
	c.JSON("GET", base+"remote?url=wrong", nil, 400)
	if got := c.JSON("POST", base+"schema", obj{"schema": lookupDoc}, 200); got["schema_type"] != "openapi" || len(got["parameters_schema"].([]any)) != 1 {
		t.Fatal("parse")
	}
	c.JSON("POST", base+"schema", obj{"schema": "bad-input"}, 400)
	body := obj{"provider": "lookup", "schema": lookupDoc, "schema_type": "openapi", "icon": obj{"background": "#000", "content": "A"}, "credentials": obj{"auth_type": "api_key_header", "api_key_value": secret}, "labels": []string{"search"}}
	c.JSON("POST", base+"add", body, 200)
	for _, private := range []bool{false, true} {
		migrated, err := s.MigrationAPI(t.Context(), c.Tenant, "lookup", private)
		data, _ := json.Marshal(migrated)
		_, has := migrated["credentials"]
		if err != nil || has != private || strings.Contains(string(data), secret) != private || migrated["provider_name"] != "lookup" ||
			migrated["schema"] != lookupDoc || migrated["source_tenant_id"] != c.Tenant || !strings.Contains(string(data), `"labels":["search"]`) {
			t.Fatalf("api tool transfer, private %v: %v", private, err)
		}
	}
	c.JSON("POST", base+"add", body, 400)
	detail := c.JSON("GET", base+"get?provider=lookup", nil, 200)
	credentials := detail["credentials"].(obj)
	if len(detail) != 9 || credentials["api_key_value"] == secret || credentials["api_key_value"] == nil || detail["description"] != "Search" || len(detail["tools"].([]any)) != 1 {
		t.Fatal("unsafe or incomplete detail")
	}
	list := c.Do("GET", "/console/api/"+base+"tools?provider=lookup", "", nil, 200)
	var tools []obj
	if json.Unmarshal(list, &tools) != nil || len(tools) != 1 || tools[0]["name"] != "lookup" || strings.Contains(string(list), secret) {
		t.Fatal("tool list")
	}
	calls := 0
	s.PreviewAPI = func(ctx context.Context, ops, name string, creds domain.Credentials, params obj) (string, error) {
		calls++
		if name != "lookup" || creds["api_key_value"] != secret || params["term"] != "books" || !strings.Contains(ops, "api.example.net") {
			t.Error("incorrect preview input")
		}
		return "response " + secret, nil
	}
	preview := obj{"schema": lookupDoc, "schema_type": "openapi", "credentials": credentials, "provider_name": "lookup", "tool_name": "lookup", "parameters": obj{"term": "books"}}
	if got := c.JSON("POST", base+"test/pre", preview, 200); got["result"] != "response [__HIDDEN__]" {
		t.Fatal("credential echo not redacted")
	}
	preview["schema"] = strings.Replace(lookupDoc, "api.example.net", "other.example.net", 1)
	if got := c.JSON("POST", base+"test/pre", preview, 200); got["error"] == nil || calls != 1 {
		t.Fatal("sent saved credential to a different API")
	}
	preview["tool_name"] = "other"
	c.JSON("POST", base+"test/pre", preview, 400)
	body["original_provider"], body["provider"], body["credentials"] = "lookup", "newName", credentials
	c.JSON("POST", base+"update", body, 200)
	saved, err := s.Store.CustomAPI(t.Context(), c.Tenant, "newName")
	if err != nil || strings.Contains(saved.API.Credentials, secret) {
		t.Fatal("encryption", err)
	}
	clear, err := s.Vault.Decrypt(t.Context(), c.Tenant, saved.API.Credentials, []string{"api_key_value"})
	if err != nil || clear["api_key_value"] != secret {
		t.Fatal("masked update lost credential", err)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", c.Account)
	c.JSON("GET", base+"get?provider=newName", nil, 200)
	c.JSON("POST", base+"delete", obj{"provider": "newName"}, 403)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1", c.Account)
	c.JSON("POST", base+"delete", obj{"provider": "newName"}, 200)
}
