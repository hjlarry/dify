package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// Exercise the real console and a separately served Agent control plane.
// Editing the source inside capture also verifies that no draft lock spans I/O.
func TestAgentComposerApplyBuild(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	var captures, deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req object
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" || json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("invalid request")
		}
		switch r.URL.Path {
		case "/home-snapshots/from-binding":
			if req["backend_binding_ref"] != "build" || uuid.Validate(req["home_snapshot_id"].(string)) != nil {
				t.Error(req)
			}
			switch captures.Add(1) {
			case 1:
				w.WriteHeader(413)
				_, _ = w.Write([]byte(`{"detail":{"message":"too large"}}`))
			case 2:
				if tag, err := db.Exec(r.Context(), `UPDATE agent_config_drafts SET config_snapshot=config_snapshot||' ' WHERE agent_id=$1 AND draft_type='debug_build'`, req["agent_id"]); err != nil || tag.RowsAffected() != 1 {
					t.Error(tag, err)
				}
				_, _ = w.Write([]byte(`{"snapshot_ref":"rejected"}`))
			case 3:
				_, _ = w.Write([]byte(`{"snapshot_ref":"saved"}`))
			default:
				t.Error("unexpected capture")
			}
		case "/home-snapshots/delete":
			if req["snapshot_ref"] != "rejected" {
				t.Error("wrong checkpoint", req)
			}
			deletes.Add(1)
			w.WriteHeader(204)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	d.env = append(d.env, "AGENT_BACKEND_BASE_URL="+server.URL, "AGENT_BACKEND_API_TOKEN=local")
	d.start("api")
	d.Login()
	created := d.JSON("POST", "agent", object{"name": "Build Apply"}, 201)
	agent, app := created["id"].(string), created["app_id"].(string)
	path := "agent/" + agent
	build := path + "/build-draft"
	apply := func(want int) object { t.Helper(); return d.JSON("POST", build+"/apply", object{}, want) }
	apply(404)
	id := d.JSON("POST", build+"/checkout", object{}, 200)["draft"].(object)["id"].(string)
	shared := d.JSON("GET", path+"/composer", nil, 200)
	draft := shared["draft"].(object)["id"]
	d.JSON("PUT", build, agentEditorSave(object{"config_note": "applied"}), 200)
	if v := apply(404); v["code"] != "agent_build_sandbox_not_found" || captures.Load() != 0 {
		t.Fatal(v)
	}
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	ws, binding := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
 VALUES($1,$2,$3,'build_draft',$4,'root','ws')`, ws, d.Tenant, app, id)
	exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
 VALUES($1,$2,$3,$4,$5,$6,'build_draft','build')`, binding, d.Tenant, app, ws, agent, id)
	exec(`UPDATE agent_config_drafts SET agent_workspace_binding_id=$1 WHERE id=$2`, binding, id)
	if v := apply(413); v["code"] != "agent_home_snapshot_too_large" || v["message"] != "too large" {
		t.Fatal(v)
	}
	if v := apply(409); v["code"] != "conflict" || deletes.Load() != 1 {
		t.Fatal(v, deletes.Load())
	}
	if v := d.JSON("GET", path+"/composer", nil, 200); v["config_revision"] != shared["config_revision"] {
		t.Fatal(v)
	}
	if v := apply(200); v["result"] != "success" || v["draft"].(object)["id"] != draft || deletes.Load() != 1 {
		t.Fatal(v)
	}
	d.JSON("GET", build, nil, 404)
	current := d.JSON("GET", path+"/composer", nil, 200)
	if current["config_revision"] == shared["config_revision"] || current["agent_soul"].(object)["config_note"] != "applied" {
		t.Fatal(current)
	}
	var count int
	err := db.QueryRow(t.Context(), `SELECT count(*) FROM agent_config_drafts d
 JOIN agent_home_snapshots h ON h.tenant_id=d.tenant_id AND h.agent_id=d.agent_id AND h.id=d.home_snapshot_id
 JOIN agent_workspace_bindings b ON b.agent_id=d.agent_id AND b.tenant_id=d.tenant_id
 JOIN agent_workspaces w ON w.id=b.workspace_id AND w.tenant_id=b.tenant_id
 WHERE d.id=$1 AND h.snapshot_ref='saved' AND h.status='active' AND b.id=$2 AND b.status='retired' AND w.status='retired'`, draft, binding).Scan(&count)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
}
