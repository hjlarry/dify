package data

import (
	shared "github.com/langgenius/rbac/pkg/data"
	ent "github.com/langgenius/rbac/pkg/data/rbac/ent"
	"github.com/langgenius/rbac/pkg/rbac/biz"
	"github.com/langgenius/rbac/pkg/rbac/service"
	"github.com/langgenius/rbac/test/testdb"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"syscall"
	"testing"
)

func TestDifyLiveInner(t *testing.T) {
	ec, err := shared.NewEnterpriseClientWithMigrate(testdb.NewUniqueTestDataSource())
	if err != nil {
		t.Fatal(err)
	}
	client := (*ent.Client)(ec)
	defer client.Close()
	d := &Data{enterpriseClient: client}
	templates := NewAccessPolicyTemplateRepo(d, nil)
	policies := NewAccessPolicyRepo(d, nil, templates)
	roles := NewRBACRepo(d, nil)
	roleUC := biz.NewRBACUsecase(roles, policies, templates)
	policyUC := biz.NewAccessPolicyUsecase(policies, templates, roles)
	mux := http.NewServeMux()
	service.RegisterRBACInnerRoutes(mux, roleUC, policyUC, "offline-rbac")
	srv := httptest.NewServer(mux)
	defer srv.Close()
	done := make(chan os.Signal, 1)
	signal.Notify(done, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(done)
	if err := os.WriteFile(os.Getenv("RB_READY"), []byte(srv.URL), 0600); err != nil {
		t.Fatal(err)
	}
	<-done
}
