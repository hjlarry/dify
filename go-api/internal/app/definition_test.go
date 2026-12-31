package app_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSharedParametersAndIcons(t *testing.T) {
	tool, hidden := uuid.NewString(), uuid.NewString()
	h := shareHost(t, fmt.Sprintf(`{"nodes":[{"id":"1","data":{"type":"start","variables":[{"variable":"q","type":"paragraph","label":"问题","required":true}]}},
 {"id":"2","data":{"type":"tool","tool_name":"search","provider_id":"org/plugin/search","provider_type":"builtin","credential_id":"PRIVATE"}},
 {"id":"3","data":{"type":"tool","tool_name":"city","provider_id":%q,"provider_type":"api"}},
 {"id":"4","data":{"type":"tool","tool_name":"other","provider_id":%q,"provider_type":"api"}},
 {"id":"5","data":{"type":"tool","tool_name":"bad","provider_id":"bad-uuid","provider_type":"api"}},
 {"id":"note","type":"custom-note","data":{"type":"tool","credential_source":"end_user"}}],"edges":[]}`, tool, hidden))
	db := h.Storage.PG
	h.Auth.Config.ConsoleWebURL = "https://example.com/console/"
	h.Auth.Config.ConsoleAPIURL = "https://example.com"
	h.Auth.Config.AnonymousEndUserAuth = true
	insert := `INSERT INTO tool_api_providers(id,tenant_id,name,user_id,schema,schema_type_str,tools_str,icon,description,credentials_str,custom_disclaimer)
 VALUES($1,$2,'name',$3,'{}','openapi','[]',$4,'','PRIVATE','')`
	pgtest.Exec(t, db, insert, tool, h.Tenant, h.Account, `{"content":"🐼"}`)
	pgtest.Exec(t, db, insert, hidden, uuid.NewString(), h.Account, `{"content":"PRIVATE"}`)
	pgtest.Exec(t, db, `UPDATE workflows SET features='{"opening_statement":"Hello","model":"PRIVATE","show_thoughts":null,"speech_to_text":{"enabled":true},"text_to_speech":{"enabled":true},"file_upload":{"image":{"enabled":true,"number_limits":"6"}}}' WHERE app_id=$1`, h.app)
	pgtest.Exec(t, db, `INSERT INTO workflows(tenant_id,app_id,created_by,type,version,graph,features,updated_at)
 VALUES($1,$2,$3,'workflow','draft','{}','{"opening_statement":"PRIVATE"}',now())`, h.Tenant, h.app, h.Account)
	parameters := func() obj { return h.web("GET", "parameters", nil, 200) }
	contract := fmt.Sprintf(`{"app_id":%q,"providers":[],"requirements":[],"tenant_id":%q}`, h.app, h.Tenant)
	id := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO end_user_connection_revisions(id,tenant_id,app_id,fingerprint,snapshot) VALUES($1,$2,$3,$4,$5)`, id, h.Tenant, h.app, fmt.Sprintf("%x", sha256.Sum256([]byte(contract))), contract)
	p := parameters()
	if len(p) != 19 || p["speech_to_text"].(obj)["enabled"] != false || p["text_to_speech"].(obj)["enabled"] != false ||
		p["connection_revision"] != id || p["requires_end_user_connections"] != false || len(p["connection_requirements"].([]any)) != 0 ||
		p["opening_statement"] != "Hello" || p["console_web_url"] != "https://example.com/console" || p["allow_anonymous_end_user_auth"] != true ||
		p["show_thoughts"].(obj)["enabled"] != false || p["system_parameters"].(obj)["file_size_limit"] != float64(h.w.Knowledge.Files.Limits.File) ||
		p["user_input_form"].([]any)[0].(obj)["paragraph"].(obj)["label"] != "问题" {
		t.Fatal(p)
	}
	if u := p["file_upload"].(obj); u["image"] != nil || u["allowed_file_types"].([]any)[0] != "image" || u["number_limits"] != float64(6) {
		t.Fatal(u)
	}
	icons := h.web("GET", "meta", nil, 200)["tool_icons"].(obj)
	if len(icons) != 4 || icons["search"] != "https://example.com/console/api/workspaces/current/tool-provider/builtin/org/plugin/search/icon" ||
		icons["city"].(obj)["content"] != "🐼" || icons["other"].(obj)["content"] != "😁" || icons["bad"].(obj)["background"] != "#252525" {
		t.Fatal(icons)
	}
	for _, path := range []string{"/api/parameters", "/api/meta"} {
		raw, header := h.request("GET", path, "", nil, false, 200)
		if header.Get("Cache-Control") != "" || bytes.Contains(raw, []byte("PRIVATE")) {
			t.Fatal(string(raw), header)
		}
	}
	pgtest.Exec(t, db, "DELETE FROM end_user_connection_revisions WHERE app_id=$1", h.app)
	var revisions [8]string
	var requests sync.WaitGroup
	for i := range revisions {
		requests.Go(func() {
			req, err := http.NewRequestWithContext(t.Context(), "GET", h.URL+"/api/parameters", nil)
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("X-App-Code", h.code)
			req.Header.Set("X-App-Passport", h.token)
			resp, err := h.guest.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			var result obj
			if err = json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != 200 {
				t.Error(err, resp.StatusCode)
				return
			}
			revisions[i], _ = result["connection_revision"].(string)
		})
	}
	requests.Wait()
	rev := revisions[0]
	for _, v := range revisions {
		if v != rev {
			t.Fatal(revisions)
		}
	}
	if _, err := uuid.Parse(rev); err != nil || rev == id || parameters()["connection_revision"] != rev {
		t.Fatal(rev, err)
	}
	pgtest.Exec(t, db, `UPDATE workflows SET graph='{"nodes":[{"id":"tool","data":{"type":"tool","credential_source":"end_user"}}]}' WHERE app_id=$1 AND version<>'draft'`, h.app)
	h.web("GET", "parameters", nil, 400)
}

func TestSharedChatAndAgentParameters(t *testing.T) {
	h := shareHost(t, `{"nodes":[],"edges":[]}`)
	db := h.Storage.PG
	model := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO app_model_configs(id,app_id,opening_statement,pre_prompt,user_input_form,agent_mode) VALUES($1,$2,'Hello','PRIVATE','[{"text-input":{"variable":"q"}}]','{"tools":[{"tool_name":"math","provider_id":"math","provider_type":"builtin","enabled":true}]}')`, model, h.app)
	pgtest.Exec(t, db, "UPDATE apps SET mode='chat',workflow_id=NULL,app_model_config_id=$1 WHERE id=$2", model, h.app)
	p := h.web("GET", "parameters", nil, 200)
	if p["connection_revision"] != nil || p["opening_statement"] != "Hello" || p["retriever_resource"].(obj)["enabled"] != true ||
		p["user_input_form"].([]any)[0].(obj)["text-input"].(obj)["variable"] != "q" || strings.Contains(fmt.Sprint(p), "PRIVATE") {
		t.Fatal(p)
	}
	if icon := h.web("GET", "meta", nil, 200)["tool_icons"].(obj)["math"]; !strings.HasSuffix(icon.(string), "/builtin/math/icon") {
		t.Fatal(icon)
	}
	agent, version := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `UPDATE apps SET mode='agent' WHERE id=$1`, h.app)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,app_id,name,description,role,scope,source,active_config_snapshot_id) VALUES ($1,$2,$3,'Agent','','','roster','agent_app',$4)`, agent, h.Tenant, h.app, version)
	pgtest.Exec(t, db, `INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,1,$4)`, version, h.Tenant, agent,
		`{"app_features":{"show_thoughts":{"enabled":true},"opening_statement":null,"system":"PRIVATE"},"app_variables":[{"name":"N","type":"integer","default":0}],"prompt":{"system_prompt":"PRIVATE"}}`)
	h.web("GET", "parameters", nil, 404)
	pgtest.Exec(t, db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES($1,$2,$3,$4,1,'publish_draft')`, uuid.NewString(), h.Tenant, agent, version)
	p = h.web("GET", "parameters", nil, 200)
	if p["connection_revision"] != nil || p["opening_statement"] != "Hello" || p["show_thoughts"].(obj)["enabled"] != true || p["file_upload"].(obj)["enabled"] != true ||
		p["user_input_form"].([]any)[0].(obj)["number"].(obj)["default"] != float64(0) || strings.Contains(fmt.Sprint(p), "PRIVATE") {
		t.Fatal(p)
	}
}
