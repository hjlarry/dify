package acceptance_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const guestToolGraph = `{"nodes":[
 {"id":"start","data":{"type":"start","variables":[]}},
 {"id":"lookup","data":{"type":"tool","provider_type":"plugin","provider_id":"langgenius/demo/demo","tool_name":"find","credential_source":"end_user","end_user_auth":{"purpose":"Find records","allowed_credential_types":["api-key"]},"tool_parameters":{},"tool_configurations":{}}},
 {"id":"review","data":{"type":"human-input","title":"Review","form_content":"Approve lookup","delivery_methods":[{"type":"webapp"}],"inputs":[],"user_actions":[{"id":"ok","title":"Approve"}]}},
 {"id":"read","data":{"type":"tool","provider_type":"plugin","provider_id":"langgenius/demo/demo","tool_name":"read","credential_source":"reuse_node","reuse_node_id":"lookup","tool_parameters":{},"tool_configurations":{}}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"result","value_selector":["read","text"]}]}},
 {"id":"expired","data":{"type":"end","outputs":[{"variable":"state","value_selector":["review","__action_id"]}]}}
],"edges":[{"source":"start","target":"lookup"},{"source":"lookup","target":"review"},{"source":"review","sourceHandle":"ok","target":"read"},{"source":"review","sourceHandle":"__timeout","target":"expired"},{"source":"read","target":"end"}]}`

func TestGuestToolJourney(t *testing.T) {
	const first = "visitor-secret-first"
	const second = "visitor-secret-second"
	var finds, reads atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		data, _ := c.Body["data"].(object)
		creds, _ := data["credentials"].(object)
		switch c.Path {
		case "management/tool":
			decl := object{"identity": object{"name": "demo"}, "credentials_schema": []object{{"type": "secret-input", "name": "key", "required": true}}, "tools": []object{{"identity": object{"name": "find"}}, {"identity": object{"name": "read"}}}}
			mock.Reply(w, object{"tenant_id": c.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl})
		case "management/fetch/manifest":
			mock.Reply(w, object{"verified": true})
		case "dispatch/tool/validate_credentials":
			if c.Identifier != mock.Identifier || creds["key"] != first && creds["key"] != second {
				t.Error("credential validation outside selection")
			}
			mock.Send(w, object{"status": "valid", "reason_code": nil, "retryable": false})
		case "dispatch/tool/invoke":
			if c.Identifier != mock.Identifier {
				t.Error("unexpected artifact")
			}
			switch data["tool"] {
			case "find":
				finds.Add(1)
				if creds["key"] != first {
					t.Error("wrong initial credential")
				}
			case "read":
				reads.Add(1)
				if creds["key"] != second {
					t.Error("resumed execution used stale credentials")
				}
			default:
				t.Error("unexpected tool")
			}
			mock.Send(w, object{"type": "text", "message": object{"text": "record"}})
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	db := pgtest.Open(t)
	d := isolated(t, db, daemon)
	d.env = append(d.env, "CONSOLE_END_USER_AUTH_ENABLED=true", "END_USER_AUTH_ALLOW_ANONYMOUS=true")
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(guestToolGraph)
	site := d.JSON("POST", "apps/"+app+"/site/access-token-reset", nil, 200)
	headers := map[string]string{"X-App-Code": site["access_token"].(string)}
	web := func(method, path string, body any, want int) object {
		t.Helper()
		raw, _ := d.service("", method, "/api/"+path, body, want, headers)
		var out object
		if len(raw) != 0 && json.Unmarshal(raw, &out) != nil {
			t.Fatalf("%s invalid response", path)
		}
		return out
	}
	headers["X-App-Passport"] = web("GET", "passport?user_id=guest", nil, 200)["access_token"].(string)
	rev := web("GET", "parameters", nil, 200)["connection_revision"]
	id := web("POST", "connections", object{"node_id": "lookup", "connection_revision": rev, "credentials": object{"key": first}}, 201)["id"].(string)
	pause := func(id string) (string, string) {
		t.Helper()
		beforeFind, beforeRead := finds.Load(), reads.Load()
		raw, h := d.service("", "POST", "/api/workflows/run", object{"inputs": object{}, "connection_revision": rev, "connections": object{"lookup": id}}, 200, headers)
		var token, run string
		for _, frame := range d.events(raw, h) {
			if frame["event"] == "human_input_required" {
				token = frame["data"].(object)["form_token"].(string)
			}
			if frame["event"] == "workflow_paused" {
				run = frame["workflow_run_id"].(string)
			}
		}
		if run == "" || token == "" || finds.Load() != beforeFind+1 || reads.Load() != beforeRead {
			t.Fatalf("unexpected pause %s", raw)
		}
		return run, token
	}
	run, token := pause(id)
	stop()
	var payload []byte
	var stored, key string
	if err := db.QueryRow(t.Context(), `SELECT j.payload,r.connection_context,p.state_object_key FROM workflow_runs r JOIN go_workflow_jobs j ON j.run_id=r.id JOIN workflow_pauses p ON p.workflow_run_id=r.id WHERE r.id=$1 AND j.state='paused'`, run).Scan(&payload, &stored, &key); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(filepath.Join(d.dir, "storage", key))
	if err != nil || !json.Valid(snapshot) || !json.Valid(payload) || !strings.Contains(stored, id) || !bytes.Contains(payload, []byte(id)) {
		t.Fatal("missing execution state", err)
	}
	if strings.Contains(stored, first) || bytes.Contains(payload, []byte(first)) || bytes.Contains(snapshot, []byte(first)) || bytes.Contains(snapshot, []byte(id)) {
		t.Fatal("secret or grant leaked into pause state")
	}
	d.start("api")
	path := "connections/" + id
	changed := web("GET", path+"/revision", nil, 200)["connection_revision"]
	web("PATCH", path, object{"connection_revision": changed, "credentials": object{"key": second}}, 200)
	web("POST", "form/human_input/"+token, object{"action": "ok", "inputs": object{}}, 200)
	d.await("resumed personal tool", func() bool {
		var status string
		if err := db.QueryRow(t.Context(), `SELECT status FROM workflow_runs WHERE id=$1`, run).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == "failed" {
			t.Fatal("run failed after restart")
		}
		return status == "succeeded"
	})
	if finds.Load() != 1 || reads.Load() != 1 {
		t.Fatal("duplicate dispatch", finds.Load(), reads.Load())
	}

	id = web("POST", "connections", object{"node_id": "lookup", "connection_revision": rev, "credentials": object{"key": first}}, 201)["id"].(string)
	run, token = pause(id)
	web("DELETE", "connections/"+id, nil, 204)
	web("POST", "form/human_input/"+token, object{"action": "ok", "inputs": object{}}, 200)
	d.await("revoked authorization to fail the paused run", func() bool {
		var status string
		if err := db.QueryRow(t.Context(), `SELECT status FROM workflow_runs WHERE id=$1`, run).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status == "succeeded" {
			t.Fatal("revoked grant accepted")
		}
		return status == "failed"
	})
	if finds.Load() != 2 || reads.Load() != 1 {
		t.Fatal("unexpected dispatch after revocation")
	}
}
