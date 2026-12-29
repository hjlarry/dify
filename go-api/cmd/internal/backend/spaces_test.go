package backend

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
)

const jwksPath = "/console/api/knowledge-fs/.well-known/jwks.json"

func TestSpaceSettings(t *testing.T) {
	for _, raw := range []string{"", "ftp://example.com", "https://a:b@example.com", "http://remote.example.org/", "https://example.com/a", "https://example.com/%2f", "https://a?q=1", "https://a#secret"} {
		if _, err := spaceOrigin(raw, false); err == nil {
			t.Errorf("allowed invalid origin %q", raw)
		}
	}
	for _, raw := range []string{"https://example.com/", "http://localhost:5001/", "http://127.0.0.2", "http://[::1]"} {
		if _, err := spaceOrigin(raw, false); err != nil {
			t.Fatal(raw, err)
		}
	}
	t.Setenv("KNOWLEDGE_FS_ENABLED", "true")
	t.Setenv("DEPLOYMENT_EDITION", "COMMUNITY")
	t.Setenv("KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED", "false")
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_ENABLED", "false")
	api := &Backend{}
	mux := http.NewServeMux()
	if err := api.openSpaces(config.LoadFromEnv(), mux); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", jwksPath, nil))
	if w.Code != 404 {
		t.Fatal("exposed disabled keys")
	}
	t.Setenv("KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED", "true")
	if api.openSpaces(config.LoadFromEnv(), mux) == nil {
		t.Fatal("accepted missing capability configuration")
	}
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_ENABLED", "true")
	t.Setenv("KNOWLEDGE_FS_BASE_URL", "https://example.org")
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_PRIVATE_KEY_PEM", "")
	for _, edition := range []string{"ENTERPRISE", "CLOUD"} {
		t.Setenv("DEPLOYMENT_EDITION", edition)
		t.Setenv("KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED", "false")
		if api.openSpaces(config.LoadFromEnv(), nil) == nil {
			t.Fatal("accepted missing signing key", edition)
		}
	}
}

func TestWorkflowSpaceIntegration(t *testing.T) {
	pool := pgtest.Open(t)
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, pool, sql, args...) }
	owner := domain.Caller{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString(), Role: "account"}
	control, remote := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO tenants(id,name) VALUES($1,'tenant')`, owner.Tenant)
	exec(`INSERT INTO accounts(id,name,email,status) VALUES($1,'owner','owner@example.org','active')`, owner.User)
	exec(`INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')`, owner.Tenant, owner.User)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Assistant','workflow',true,true)`, owner.App, owner.Tenant)
	exec(`INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state)
 VALUES ($1,$2,$3,'seed',$4,'active')`, control, owner.Tenant, owner.User, remote)
	exec(`INSERT INTO knowledge_fs_authorization_revisions(id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence)
 VALUES(gen_random_uuid(),$1,$2,3,5,7,2,0)`, owner.Tenant, control)
	exec(`INSERT INTO app_knowledge_fs_space_joins(id,tenant_id,control_space_id,app_id,join_type,status) VALUES(gen_random_uuid(),$1,$2,$3,'workflow','active')`, owner.Tenant, control, owner.App)
	exec(`INSERT INTO knowledge_fs_external_access_policies(id,tenant_id,control_space_id,agent_enabled,workflow_enabled) VALUES(gen_random_uuid(),$1,$2,false,true)`, owner.Tenant, control)
	exec(`INSERT INTO knowledge_fs_workspace_cutover_ledgers(id,tenant_id,phase,freeze_at,cutover_at,product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,source_revision_watermark,applied_revision_watermark)
 VALUES(gen_random_uuid(),$1,'observing',now(),now(),true,true,true,true,'{}','{}')`, owner.Tenant)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		token := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if r.URL.Path != "/knowledge-spaces/"+remote+"/retrieval-tests" || len(token) != 3 {
			t.Error("unexpected knowledge request")
			return
		}
		raw, err := base64.RawURLEncoding.DecodeString(token[1])
		var claims domain.Object
		if err != nil || json.Unmarshal(raw, &claims) != nil || claims["azp"] != "dify-workflow" || claims["actor"] != "dify-app:"+owner.App || claims["action"] != "queries.retrieval_test" || claims["exp"].(float64)-claims["iat"].(float64) != 12 {
			t.Error("wrong grant")
		}
		_, _ = io.WriteString(w, `{"mode":"fast","metrics":{"totalMs":1},"traceId":"traced","items":[]}`)
	}))
	defer server.Close()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGE_FS_BASE_URL", server.URL)
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_SIGNING_KID", "active")
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_PRIVATE_KEY_PEM", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_PREVIOUS_PUBLIC_JWKS", "")
	t.Setenv("KNOWLEDGE_FS_CAPABILITY_V2_MAX_TTL_SECONDS", "12")
	t.Setenv("KNOWLEDGE_FS_JWKS_CACHE_MAX_AGE_SECONDS", "60")
	cfg := config.Config{Console: config.Console{KnowledgeFS: true}, SpaceCapabilities: true}
	for _, mux := range []*http.ServeMux{http.NewServeMux(), nil} {
		b := Backend{Knowledge: &usecase.Service{Store: &repo.Store{Pool: pool}}, Workflows: &workflow.Service{}}
		if err := b.openSpaces(cfg, mux); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.closeSpace)
		if b.Knowledge.Spaces == nil {
			t.Fatal("missing agent client")
		}
		if mux != nil {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", jwksPath, nil))
			var jwks struct {
				Keys []domain.Object `json:"keys"`
			}
			if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=60, must-revalidate" || json.Unmarshal(w.Body.Bytes(), &jwks) != nil || len(jwks.Keys) != 1 || jwks.Keys[0]["kid"] != "active" || jwks.Keys[0]["n"] != base64.RawURLEncoding.EncodeToString(key.N.Bytes()) || len(jwks.Keys[0]) != 6 {
				t.Fatal("invalid public key response")
			}
		}
		q := domain.SpaceQuery{Caller: owner, QueryID: uuid.NewString(), ControlSpace: control, Query: "where?"}
		out, err := b.Workflows.Runtime.Retrieval.Space(t.Context(), q)
		if err != nil || out.Trace != "traced" {
			t.Fatal("missing retrieval", err)
		}
		q.Caller.App = uuid.NewString()
		if _, err = b.Workflows.Runtime.Retrieval.Space(t.Context(), q); err == nil {
			t.Fatal("unbound caller")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("incorrect remote call count", calls.Load())
	}
}
