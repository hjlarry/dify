package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"testing"
)

type configHost struct {
	*deployment
	agent, snapshot, shared, build string
}

func agentConfigHost(t *testing.T, config string) configHost {
	t.Helper()
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=build-key")
	d.start("api")
	d.Login()
	h := configHost{d, uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id) VALUES($1,$2,'Writer','','','roster','roster',$3)`, h.agent, h.Tenant, h.snapshot)
	pgtest.Exec(t, db, `INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,'{"config_note":"release"}')`, h.snapshot, h.Tenant, h.agent)
	pgtest.Exec(t, db, `INSERT INTO agent_config_drafts(id,tenant_id,agent_id,draft_type,draft_owner_key,account_id,config_snapshot) VALUES($1,$2,$3,'draft','shared',NULL,'{"config_note":"draft"}'),($4,$2,$3,'debug_build',$5::text,$5::text::uuid,$6)`, h.shared, h.Tenant, h.agent, h.build, h.Account, config)
	return h
}
func (h configHost) request(method, path string, input object, code int) object {
	h.T.Helper()
	b, _ := h.service("", method, "/inner/api/agent-config/"+h.agent+"/"+path, input, code, map[string]string{"X-Inner-Api-Key": "build-key"})
	var result object
	if err := json.Unmarshal(b, &result); err != nil {
		h.T.Fatal(err, string(b))
	}
	return result
}
func (h configHost) read(path, version, kind, user string, code int) object {
	h.T.Helper()
	return h.request("GET", path+"?tenant_id="+h.Tenant+"&config_version_kind="+kind+"&config_version_id="+version+"&user_id="+user, nil, code)
}
func TestAgentConfigDraftOwner(t *testing.T) {
	h := agentConfigHost(t, `{"config_note":"private","prompt":{"system_prompt":"原文"},"env":{"variables":[{"key":"TOKEN","value":"hidden"}]}}`)
	for kind, id := range map[string]string{"snapshot": h.snapshot, "draft": h.shared, "build_draft": h.build} {
		m := h.read("manifest", id, kind, h.Account, 200)
		ver := m["config_version"].(object)
		if ver["id"] != id || ver["kind"] != kind || ver["writable"] != (kind != "snapshot") || m["note"] != map[string]string{"snapshot": "release", "draft": "draft", "build_draft": "private"}[kind] {
			t.Fatal(m)
		}
	}
	if r := h.read("prompt", h.build, "build_draft", h.Account, 200); r["prompt"] != "原文" {
		t.Fatal(r)
	}
	if r := h.read("manifest", h.build, "build_draft", "", 400); r["code"] != "missing_user_id" {
		t.Fatal(r)
	}
	h.read("manifest", h.build, "build_draft", uuid.NewString(), 404)
	h.read("manifest", h.shared, "build_draft", h.Account, 404)
	h.read("manifest", h.build, "draft", h.Account, 404)
	h.read("manifest", h.snapshot, "draft", h.Account, 404)
	h.read("manifest", h.build, "snapshot", h.Account, 404)
	h.read("manifest", h.shared, "draft", "", 200)
}
