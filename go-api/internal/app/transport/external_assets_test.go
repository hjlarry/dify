package transport_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func externalFixture(f *fixture, name string, enabled bool) string {
	id, rev := uuid.NewString(), uuid.NewString()
	pgtest.Exec(f.t, f.db, `INSERT INTO agents(id,tenant_id,name,role,description,agent_kind,scope,source,created_by)
 VALUES($1,$2,$3,'assistant','saved','external_a2a','roster','roster',$4)`, id, f.tenant, name, f.account)
	pgtest.Exec(f.t, f.db, `INSERT INTO external_agent_heads(agent_id,tenant_id,active_connection_revision_id,enabled,tracing_enabled,metadata_revision,row_version,test_display_generation,overrides,created_at,updated_at) VALUES ($1,$2,$3,$4,false,1,1,1,'[]',now(),now())`, id, f.tenant, rev, enabled)
	pgtest.Exec(f.t, f.db, `INSERT INTO external_agent_connection_revisions(id,tenant_id,agent_id,endpoint,interface_url,auth_type,credential_ciphertext,agent_card,capabilities,fingerprint,auth_check,created_by,verified_at,profile,created_at)
 VALUES($1,$2,$3,'https://example.org/agent','https://example.org/a2a','bearer','sensitive-token',
 '{"name":"remote","defaultInputModes":["text/x-markdown; charset=UTF-8","image/*"],"skills":[{"inputModes":["application/pdf"]}],"secret":"sensitive-key"}',
 '{"traceability_supported":false}','first','unverified',$4,now(),'a2a-1.0-http-json.v1',now())`, rev, f.tenant, id, f.account)
	return id
}

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAssetVisibility(t *testing.T) {
	f := setup(t)
	t.Setenv("EXTERNAL_AGENTS_ENABLED", "false")
	t.Setenv("UPLOAD_IMAGE_FILE_SIZE_LIMIT", "3")
	t.Setenv("EXTERNAL_AGENTS_DOCUMENT_BYTES", "0")
	f.auth.Config.ExternalAgents = config.LoadFromEnv().ExternalAgents
	base := "/external-agents"
	caps := base + "/capabilities"
	profile := f.call("GET", caps, "", 200)
	files := profile["limits"].(map[string]any)["files"].(map[string]any)
	if profile["enabled"] != false || profile["protocol"] != "a2a-1.0.1" || profile["transport"] != "HTTP+JSON" || len(profile["input_file_types"].([]any)) != 5 || files["max_image_bytes"] != float64(3<<20) || files["max_document_bytes"] != float64(0) {
		t.Fatal(profile)
	}
	agent := externalFixture(f, "Sales_100%", true)
	other := externalFixture(f, "Sales2", false)
	path := base + "/" + agent
	f.call("GET", caps+"?agent_id=bad", "", 422)
	f.call("GET", caps+"?agent_id="+uuid.NewString(), "", 404)
	profile = f.call("GET", caps+"?agent_id="+agent, "", 200)
	modes, _ := json.Marshal(profile["input_file_modes"])
	if string(modes) != `["image/jpeg","image/png","text/markdown"]` {
		t.Fatal(profile)
	}
	page := f.call("GET", base+"?enabled=false&connected_by_me=true&limit=1", "", 200)
	item := page["items"].([]any)[0].(map[string]any)
	if page["enabled_count"] != float64(1) || page["disabled_count"] != float64(1) || page["total"] != float64(1) || item["id"] != other || item["reference_count"] != float64(0) {
		t.Fatal(page)
	}
	page = f.call("GET", base+"?keyword=%25", "", 200)
	if page["total"] != float64(1) {
		t.Fatal(page)
	}
	for i, tag := range []string{uuid.NewString(), uuid.NewString()} {
		pgtest.Exec(t, f.db, `INSERT INTO tags(id,tenant_id,type,name,created_by) VALUES ($1,$2,'agent',$3,$4)`, tag, f.tenant, tag, f.account)
		pgtest.Exec(t, f.db, `INSERT INTO tag_bindings(tenant_id,tag_id,target_id,created_by) VALUES ($1,$2,$3,$4)`, f.tenant, tag, agent, f.account)
		if i == 0 {
			pgtest.Exec(t, f.db, `INSERT INTO tag_bindings(tenant_id,tag_id,target_id,created_by) VALUES ($1,$2,$3,$4)`, f.tenant, tag, other, f.account)
		}
	}
	detail := f.call("GET", path, "", 200)
	raw, _ := json.Marshal(detail)
	if strings.Contains(string(raw), "sensitive") || detail["connection"].(map[string]any)["has_credential"] != true {
		t.Fatal("incorrect credential projection")
	}
	tags := detail["asset"].(map[string]any)["tags"].([]any)
	page = f.call("GET", base+"?tag_ids="+tags[0].(map[string]any)["id"].(string)+"&tag_ids="+tags[1].(map[string]any)["id"].(string), "", 200)
	if page["total"] != float64(1) {
		t.Fatal(page)
	}
	refs := f.call("GET", path+"/references", "", 200)
	if refs["may_have_in_flight"] != false || len(refs["apps"].([]any)) != 0 {
		t.Fatal(refs)
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='normal' WHERE tenant_id=$1 AND account_id=$2", f.tenant, f.account)
	page = f.call("GET", base, "", 200)
	if page["items"].([]any)[0].(map[string]any)["reference_count"] != nil {
		t.Fatal(page)
	}
	f.call("GET", path, "", 403)
	f.call("GET", caps+"?agent_id="+agent, "", 403)
	f.call("GET", path+"/references", "", 403)
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='owner' WHERE tenant_id=$1 AND account_id=$2", f.tenant, f.account)
	pgtest.Exec(t, f.db, "UPDATE external_agent_heads SET tenant_id=gen_random_uuid() WHERE agent_id=$1", agent)
	f.call("GET", path, "", 404)
}
