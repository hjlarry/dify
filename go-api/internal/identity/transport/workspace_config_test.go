package transport_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkspaceBranding(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	f.auth.Config.ReplaceLogo = true
	f.auth.Config.FilesURL = "https://files.example.org/"
	const cfg = "/console/api/workspaces/custom-config"
	const info = "/console/api/workspaces/info"
	ws := payload(f.expect("GET", "/console/api/workspaces", "", jar, 200))["workspaces"].([]any)[0].(map[string]any)["id"].(string)
	if d := payload(f.expect("GET", cfg, "", jar, 200)); len(d) != 2 || d["remove_webapp_brand"] != false || d["replace_webapp_logo"] != nil {
		t.Fatal(d)
	}
	logo, foreign := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `insert into upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by)
 values ($1,$2,'local','brand','brand.png',20,'png',$3),($4,$5,'local','foreign','foreign.png',40,'png',$3)`, logo, ws, uuid.NewString(), foreign, uuid.NewString())
	body := func(id string) string { return fmt.Sprintf(`{"replace_webapp_logo":%q}`, id) }
	for _, id := range []string{foreign, uuid.NewString(), "invalid"} {
		f.expect("POST", cfg, body(id), jar, 400)
	}
	codes := make(chan int, 3)
	for _, val := range []string{body(logo), `{"remove_webapp_brand":true}`} {
		go func() { codes <- f.send("POST", cfg, val, jar, true).Code }()
	}
	go func() { codes <- f.send("POST", info, `{"name":"renamed"}`, jar, true).Code }()
	for range 3 {
		if status := <-codes; status != 200 {
			t.Fatal(status)
		}
	}
	want := "https://files.example.org/files/workspaces/" + ws + "/webapp-logo"
	if d := payload(f.expect("GET", cfg, "", jar, 200)); d["replace_webapp_logo"] != want || d["remove_webapp_brand"] != true {
		t.Fatal(d)
	}
	d := payload(f.expect("POST", cfg, `{"remove_webapp_brand":null,"replace_webapp_logo":null}`, jar, 200))
	tenant := d["tenant"].(map[string]any)
	brand := tenant["custom_config"].(map[string]any)
	if d["result"] != "success" || tenant["name"] != "renamed" || brand["replace_webapp_logo"] != want || brand["remove_webapp_brand"] != true {
		t.Fatal(d)
	}
	f.auth.Config.ReplaceLogo = false
	if d = payload(f.expect("POST", info, `{"name":"new"}`, jar, 200)); d["tenant"].(map[string]any)["custom_config"] != nil {
		t.Fatal(d)
	}
	f.expect("POST", cfg, body(""), jar, 200)
	if d = payload(f.expect("GET", cfg, "", jar, 200)); d["replace_webapp_logo"] != nil || d["remove_webapp_brand"] != true {
		t.Fatal(d)
	}
}
func TestCloudWorkspaceBranding(t *testing.T) {
	f := mailFixture(t)
	jar := f.cloudRegistration()
	f.auth.Config.AllowCreateWorkspace = true
	f.expect("POST", activateWorkspacePath, activateWorkspaceBody, jar, 200)
	const cfg = "/console/api/workspaces/custom-config"
	f.expect("POST", cfg, `{"remove_webapp_brand":true}`, jar, 403)
	if d := payload(f.expect("GET", cfg, "", jar, 200)); d["remove_webapp_brand"] != false {
		t.Fatal(d)
	}
}

func TestWorkspaceEditionAdmission(t *testing.T) {
	f := fixture(t)
	const path = "/console/api/workspaces/current/permission"
	jar := f.setup()
	f.expect("GET", path, "", nil, 401)
	f.expect("GET", path, "", jar, 404)
	f.expect("POST", activateWorkspacePath, activateWorkspaceBody, jar, 404)
	f.auth.Config.Edition = "ENTERPRISE"
	f.auth.Config.EnterpriseEnabled = true
	f.auth.Enterprise = &enterpriseInvitations{allowed: true}
	jar = collect(f.expect("POST", "/console/api/login", loginJSON(testPassword), nil, 200))
	d := payload(f.expect("GET", path, "", jar, 200))
	ws := payload(f.expect("GET", "/console/api/workspaces/current/summary", "", jar, 200))
	if len(d) != 3 || d["workspace_id"] != ws["id"] || d["allow_member_invite"] != true || d["allow_owner_transfer"] != false {
		t.Fatal(d)
	}
}
