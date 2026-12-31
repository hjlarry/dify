package transport_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func drainAccessSync(t *testing.T, f *consoleFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.auth.RunAccessSync(ctx, slog.New(slog.DiscardHandler)) }()
	for f.redis.Exists("isolated:go:resource_access:due") {
		select {
		case err := <-done:
			t.Fatal("sync incomplete", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	<-done
}

// spec: workspace-rbac/cloud-sandbox-rejects-rbac-management-mutations-while-allowing-reads
func TestResourceWhitelists(t *testing.T) {
	testRoleEditions(t, verifyResourceWhitelists)
}

func verifyResourceWhitelists(t *testing.T, f *consoleFixture, jar cookies) {
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	resource := uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, q, args...) }
	exec("INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'App','chat',true,true)", resource, tenant)
	exec("INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'Dataset',$3)", resource, tenant, owner)
	exec("INSERT INTO agents(id,tenant_id,name,description,scope,source,role) VALUES($1,$2,'Agent','','workspace','local','agent')", resource, tenant)
	exec(`WITH users AS (INSERT INTO accounts(name,email,status)
 SELECT 'Name',n||'@example.org','active' FROM generate_series(1,504) n RETURNING id)
 INSERT INTO tenant_account_joins(tenant_id,account_id,role) SELECT $1,id,'normal' FROM users`, tenant)
	seen := map[string]map[string]bool{}
	withResourceRBAC(t, f, tenant, owner, func(w http.ResponseWriter, r *http.Request) {
		suffix := strings.TrimPrefix(r.URL.Path, "/inner/api/rbac/")
		if suffix == "whitelist/configs" {
			var req struct{ Resources []commercial.WhitelistConfig }
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Resources) != 1 || req.Resources[0].Resource != resource {
				t.Error(req)
				http.Error(w, "scope", 400)
				return
			}
			item := req.Resources[0]
			// The agent was changed again after its job had been submitted.
			item.Automatic = item.Kind != "agent"
			_ = json.NewEncoder(w).Encode(commercial.WhitelistConfigs{Data: []commercial.WhitelistConfig{item}})
			return
		}
		kind, route, _ := strings.Cut(suffix, "s/")
		switch route {
		case "whitelist":
			if r.URL.Query().Get(kind+"_id") != resource {
				t.Error(r.URL)
			}
			_, _ = fmt.Fprintf(w, `{"account_ids":[%q],"automatic_include_workspace_members":true}`, owner)
		case "whitelist/members/batch":
			var req struct{ Data []map[string]any }
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Data) != 1 {
				t.Error(req)
				http.Error(w, "data", 400)
				return
			}
			v := req.Data[0]
			ids := v["account_ids"].([]any)
			if v[kind+"_id"] != resource || v["policy_id"] != "default" || len(ids) != 500 && len(ids) != 5 {
				t.Error(kind, len(ids))
			}
			if seen[kind] == nil {
				seen[kind] = map[string]bool{}
			}
			for _, id := range ids {
				key := id.(string)
				if seen[kind][key] {
					t.Error("duplicated page", kind)
				}
				seen[kind][key] = true
			}
			_, _ = fmt.Fprint(w, `{}`)
		default:
			t.Error(suffix)
			http.NotFound(w, r)
		}
	})
	for _, kind := range []string{"app", "dataset", "agent"} {
		path := accessBase + kind + "s/" + resource + "/whitelist"
		list := payload(f.expect("GET", path, "", jar, 200))
		if len(list) != 1 || list["account_ids"].([]any)[0] != owner {
			t.Fatal(list)
		}
		config := payload(f.expect("GET", path+"_config", "", jar, 200))
		if len(config) != 1 || config["automatic_include_workspace_members"] != true {
			t.Fatal(config)
		}
		f.expect("PUT", path, "{}", jar, 422)
		f.expect("PUT", path, `{"automatic_include_workspace_members":false}`, jar, 200)
		f.expect("PUT", path, `{"automatic_include_workspace_members":true}`, jar, 200)
	}
	drainAccessSync(t, f)
	for _, kind := range []string{"app", "dataset"} {
		if len(seen[kind]) != 505 || !seen[kind][owner] {
			t.Fatal(kind, len(seen[kind]))
		}
	}
	if len(seen["agent"]) != 0 {
		t.Fatal("disabled inclusion")
	}
}

func TestJoinedResourceSync(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	member, stale, active := uuid.NewString(), uuid.NewString(), uuid.NewString()
	resource, private := uuid.NewString(), uuid.NewString()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, q, args...) }
	exec("INSERT INTO accounts(id,email,name,status) VALUES($1,'guest@example.org','New','active')", member)
	exec("INSERT INTO tenant_account_joins(id,tenant_id,account_id,role) VALUES($1,$2,$3,'editor')", active, tenant, member)
	exec("INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'App','chat',true,true),($3,$2,'Private','chat',true,true)", resource, tenant, private)
	exec("INSERT INTO datasets(id,tenant_id,name,created_by) VALUES($1,$2,'Docs',$3)", resource, tenant, owner)
	exec("INSERT INTO agents(id,tenant_id,name,description,scope,source,role) VALUES($1,$2,'Agent','','workspace','local','agent')", resource, tenant)
	seen := map[string]int{}
	withResourceRBAC(t, f, tenant, owner, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/inner/api/rbac/")
		if path == "whitelist/configs" {
			var query struct{ Resources []commercial.WhitelistConfig }
			if json.NewDecoder(r.Body).Decode(&query) != nil {
				t.Error("configs")
				return
			}
			for i, item := range query.Resources {
				query.Resources[i].Automatic = item.Resource == resource
			}
			_ = json.NewEncoder(w).Encode(commercial.WhitelistConfigs{Data: query.Resources})
			return
		}
		kind, action, _ := strings.Cut(path, "s/")
		var req struct{ Data []map[string]any }
		if action != "whitelist/members/batch" || json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Data) != 1 {
			t.Error(path, req)
			http.Error(w, "body", 400)
			return
		}
		batch := req.Data[0]
		if batch[kind+"_id"] != resource || batch["policy_id"] != "default" || fmt.Sprint(batch["account_ids"]) != "["+member+"]" {
			t.Error(batch)
		}
		seen[kind]++
		_, _ = fmt.Fprint(w, `{}`)
	})
	for _, join := range []string{stale, active} {
		j := domain.AccessSync{ID: uuid.NewString(), Tenant: tenant, Actor: owner, Member: member, Kind: "app", Join: join}
		if err := f.auth.Sessions.QueueAccessSync(t.Context(), j); err != nil {
			t.Fatal(err)
		}
		drainAccessSync(t, f)
		if join == stale && len(seen) != 0 {
			t.Fatal("job from an earlier membership", seen)
		}
	}
	for _, kind := range []string{"app", "dataset", "agent"} {
		if seen[kind] != 1 {
			t.Fatal(seen)
		}
	}
}
