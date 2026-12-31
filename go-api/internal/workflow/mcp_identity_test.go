package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	models "github.com/langgenius/dify/go-api/internal/provider/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestMCPForwardedIdentity(t *testing.T) {
	tenant, account, visitor, app := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "POST" || r.URL.Path != "/inner/api/mcp/issue-token" || r.Header.Get("Enterprise-Api-Secret-Key") != "ee" || r.URL.RawQuery != "" {
			t.Error("invalid enterprise endpoint")
		}
		var v map[string]string
		if json.NewDecoder(r.Body).Decode(&v) != nil || len(v) != 5 || v["tenant_id"] != tenant || v["app_id"] != app || v["user_type"] != map[string]string{account: "account", visitor: "end_user"}[v["user_id"]] {
			t.Error("incorrect actor binding")
		}
		switch v["audience"] {
		case "https://tools.example/mcp":
			_, _ = fmt.Fprint(w, `{"expires_at":2030030232.2,"token":"bound-token"}`)
		case "https://tools.example/missing":
			_, _ = fmt.Fprint(w, `{"token":"never-forward"}`)
		default:
			w.WriteHeader(428)
			_, _ = fmt.Fprint(w, `{"message":"sensitive"}`)
		}
	}))
	defer srv.Close()
	cfg := config.Config{Edition: "ENTERPRISE", EnterpriseAPIURL: srv.URL, EnterpriseAPISecret: "ee"}
	_, enterprise, err := httpclient.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	auth := &accounts.Console{Config: cfg, Enterprise: enterprise}
	s := Service{Providers: &models.Service{Auth: auth}}
	owner := domain.RunOwner{Tenant: tenant, App: app, User: account, Role: "account"}
	for role, user := range map[string]string{"account": account, "end-user": visitor} {
		owner.Role, owner.User = role, user
		if token, err := s.mcpIdentity(t.Context(), owner, "https://tools.example/mcp"); err != nil || token != "bound-token" {
			t.Fatal("issue", err)
		}
	}
	for _, url := range []string{"https://tools.example/missing", "https://tools.example/rejected"} {
		if token, err := s.mcpIdentity(t.Context(), owner, url); token != "" || !errors.Is(err, commercial.ErrMCPIdentity) || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("unverified token or exposed reason")
		}
	}
	auth.Config.Edition = "COMMUNITY"
	if token, err := s.mcpIdentity(t.Context(), owner, "https://tools.example/mcp"); err == nil || token != "" || requests.Load() != 4 {
		t.Fatal("enterprise gate")
	}
}
