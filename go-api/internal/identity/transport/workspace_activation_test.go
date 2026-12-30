package transport_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const activateWorkspacePath = "/console/api/workspaces/activate"
const activateWorkspaceBody = `{"name":"  我的空间  "}`

func (f *consoleFixture) cloudRegistration() cookies {
	f.t.Helper()
	f.auth.Config.Edition = "CLOUD"
	f.auth.Config.AllowRegister = true
	token := f.registrationProof("cloud@example.org")
	tokens := payload(f.expect("POST", emailRegister, passwordBody(token), nil, 200))["data"].(map[string]any)
	jar := cookies{}
	for key, v := range tokens {
		jar[f.auth.Config.CookieName(key)] = v.(string)
	}
	return jar
}

func TestWorkspaceActivation(t *testing.T) {
	f := mailFixture(t)
	f.expect("POST", activateWorkspacePath, activateWorkspaceBody, nil, 404)
	jar := f.cloudRegistration()
	f.expect("POST", activateWorkspacePath, activateWorkspaceBody, nil, 401)
	if r := f.send("POST", activateWorkspacePath, activateWorkspaceBody, jar, false); r.Code != 401 {
		t.Fatal(r.Code)
	}
	f.expect("POST", activateWorkspacePath, `{"name":"  "}`, jar, 422)
	f.expect("POST", activateWorkspacePath, `{"name":"`+strings.Repeat("云", 256)+`"}`, jar, 422)
	f.expect("POST", activateWorkspacePath, activateWorkspaceBody, jar, 400)
	f.auth.Config.AllowCreateWorkspace = true
	const tabs = 10
	responses := make(chan *httptest.ResponseRecorder, tabs)
	for range tabs {
		go func() { responses <- f.send("POST", activateWorkspacePath, activateWorkspaceBody, jar, true) }()
	}
	var id string
	var created float64
	for range tabs {
		r := <-responses
		if r.Code != 200 {
			t.Error(r.Code, r.Body.String())
			continue
		}
		d := payload(r)
		if id == "" {
			id = d["workspace_id"].(string)
			created = d["first_workspace_created_at"].(float64)
		}
		if uuid.Validate(id) != nil || created <= 0 || d["workspace_id"] != id || d["first_workspace_created_at"] != created || len(d) != 2 {
			t.Fatal(d)
		}
	}
	var n int
	var name string
	if err := f.db.QueryRow(t.Context(), `select count(*),min(name) from tenants`).Scan(&n, &name); err != nil || n != 1 || name != "我的空间" {
		t.Fatal(n, name, err)
	}
	f.auth.Config.AllowCreateWorkspace = false
	if d := payload(f.expect("POST", activateWorkspacePath, `{"name":"do not rename"}`, jar, 200)); d["workspace_id"] != id {
		t.Fatal(d)
	}
	if d := payload(f.expect("GET", "/console/api/account/profile", "", jar, 200)); d["first_workspace_created_at"] != created {
		t.Fatal(d)
	}
	pgtest.Exec(t, f.db, "update accounts set status='banned'")
	f.expect("POST", activateWorkspacePath, activateWorkspaceBody, jar, 401)
}

func TestWorkspaceActivationJoined(t *testing.T) {
	f := mailFixture(t)
	jar := f.cloudRegistration()
	current := uuid.NewString()
	pgtest.Exec(t, f.db, `insert into tenants(id,name)values ($1,'joined')`, current)
	pgtest.Exec(t, f.db, `insert into tenant_account_joins(account_id,tenant_id,role,current) select id,$1,'normal',true from accounts`, current)
	d := payload(f.expect("POST", activateWorkspacePath, activateWorkspaceBody, jar, 200))
	if d["workspace_id"] != current || d["first_workspace_created_at"] != nil || len(d) != 2 {
		t.Fatal(d)
	}
	var ok bool
	if err := f.db.QueryRow(t.Context(), `select status='active' and initialized_at is not null and first_workspace_created_at is null and (select count(*) from tenants)=1 from accounts`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
