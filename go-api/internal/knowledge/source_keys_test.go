package knowledge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestLegacySourceKeys(t *testing.T) {
	c := withSources(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { t.Error(call.Path) })
	ctx := t.Context()
	var calls atomic.Int32
	c.svc.ValidateSourceKey = func(_ context.Context, a domain.WebAccess) error {
		if a.Key != "fixture-key" {
			t.Error("validation received wrong key")
		}
		calls.Add(1)
		if a.Provider == "firecrawl" {
			return domain.ErrBindingDown
		}
		if a.Provider == "jinareader" {
			return domain.ErrBindingRejected
		}
		return nil
	}
	const path = "api-key-auth/data-source"
	list := func() []any { t.Helper(); return c.JSON("GET", path, nil, 200)["sources"].([]any) }
	create := func(name, kind string, status int) object {
		t.Helper()
		return c.JSON("POST", path+"/binding", object{"category": "website", "provider": name, "credentials": object{"auth_type": kind, "config": object{"api_key": "fixture-key", "region": "custom"}}}, status)
	}
	if create("other", "bearer", 400)["code"] != "unsupported_data_source_api_key_auth_provider" || create("watercrawl", "bearer", 400)["code"] != "invalid_data_source_api_key_auth_credentials" || create("firecrawl", "bearer", 502)["code"] != "data_source_api_key_auth_provider_unavailable" || create("jinareader", "bearer", 400)["code"] != "data_source_api_key_auth_credentials_rejected" {
		t.Fatal("validation errors")
	}
	if calls.Load() != 2 || len(list()) != 0 {
		t.Fatal("invalid binding persisted")
	}
	create("watercrawl", "x-api-key", 200)
	items := list()
	if len(items) != 1 {
		t.Fatal(len(items))
	}
	v := items[0].(object)
	if len(v) != 6 || v["provider"] != "watercrawl" || v["disabled"] != false || v["category"] != "website" || v["created_at"] == nil || v["updated_at"] == nil {
		t.Fatal("listing included credentials or missed fields")
	}
	id := v["id"].(string)
	var raw string
	if err := c.Storage.PG.QueryRow(ctx, "SELECT credentials FROM data_source_api_key_auth_bindings WHERE id=$1", id).Scan(&raw); err != nil || strings.Contains(raw, "fixture-key") {
		t.Fatal("plaintext key", err)
	}
	var stored struct {
		Kind   string          `json:"auth_type"`
		Config json.RawMessage `json:"config"`
	}
	if json.Unmarshal([]byte(raw), &stored) != nil || stored.Kind != "x-api-key" {
		t.Fatal("legacy record format")
	}
	config, err := c.svc.Vault.Decrypt(ctx, c.Tenant, string(stored.Config), []string{"api_key"})
	if err != nil || config["api_key"] != "fixture-key" || config["region"] != "custom" {
		t.Fatal("decryption", err)
	}
	if err = c.svc.Store.DeleteSourceKey(ctx, uuid.NewString(), id); err != nil || len(list()) != 1 {
		t.Fatal("cross tenant deletion", err)
	}
	role := func(value string) {
		pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role=$1 WHERE account_id=$2", value, c.Account)
	}
	role("normal")
	if len(list()) != 1 {
		t.Fatal("member list")
	}
	create("watercrawl", "x-api-key", 403)
	c.JSON("DELETE", path+"/"+id, nil, 403)
	role("owner")
	for range 2 {
		c.JSON("DELETE", path+"/"+id, nil, 204)
	}
	if len(list()) != 0 {
		t.Fatal("delete failed")
	}
}
