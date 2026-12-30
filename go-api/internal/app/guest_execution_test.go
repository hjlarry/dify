package app_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func runGuestGraph(chat bool) string {
	final := `{"type":"end","outputs":[{"variable":"result","value_selector":["b","text"]}]}`
	if chat {
		final = `{"type":"answer","answer":"{{#b.text#}}"}`
	}
	graph := strings.ReplaceAll(personalGraph, `"type":"tool"`, `"type":"tool","tool_parameters":{},"tool_configurations":{}`)
	return strings.Replace(graph, `],"edges":[]}`, `,{"id":"e","data":`+final+`}],"edges":[{"source":"s","target":"a"},{"source":"a","target":"b"},{"source":"b","target":"e"}]}`, 1)
}

func TestGuestToolExecution(t *testing.T) {
	for _, mode := range []string{"workflow", "advanced-chat"} {
		t.Run(mode, func(t *testing.T) {
			chat := mode == "advanced-chat"
			var checked, invoked atomic.Int32
			var actor atomic.Value
			const secret = "private-tool-secret-123"
			d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
				data, _ := c.Body["data"].(obj)
				creds, _ := data["credentials"].(obj)
				switch c.Path {
				case "management/tool":
					decl := obj{"identity": obj{"name": "search"}, "credentials_schema": []obj{{"name": "key", "type": "secret-input", "required": true}},
						"oauth_schema": obj{"credentials_schema": []obj{{"name": "access_token", "type": "secret-input"}}, "client_schema": []obj{{"name": "client_id", "type": "text-input"}}},
						"tools":        []obj{{"identity": obj{"name": "find"}}, {"identity": obj{"name": "read"}}}}
					mock.Reply(w, obj{"tenant_id": c.Tenant, "provider": "search", "plugin_id": "org/demo", "plugin_unique_identifier": personalArtifact, "declaration": decl})
				case "management/fetch/manifest":
					mock.Reply(w, obj{"verified": true})
				case "dispatch/tool/validate_credentials", "dispatch/tool/invoke":
					if creds["key"] != secret || c.Identifier != personalArtifact || c.Body["user_id"] != actor.Load() {
						t.Error("incorrect guest credential, artifact or visitor", c.Path)
					}
					if c.Path == "dispatch/tool/validate_credentials" {
						checked.Add(1)
						mock.Send(w, obj{"status": "valid", "reason_code": nil, "retryable": false})
					} else {
						invoked.Add(1)
						mock.Send(w, obj{"type": "text", "message": obj{"text": data["tool"]}})
					}
				default:
					t.Errorf("unexpected daemon request %q", c.Path)
					http.NotFound(w, r)
				}
			})
			h := shareHostWithDaemon(t, runGuestGraph(chat), d.URL, mock.Key)
			h.Auth.Config.AnonymousEndUserAuth = true
			db := h.Storage.PG
			guest := h.web("GET", "site", nil, 200)["end_user_id"].(string)
			actor.Store(guest)
			path := "workflows/run"
			body := obj{"inputs": obj{}}
			if chat {
				pgtest.Exec(t, db, `UPDATE apps SET mode='advanced-chat' WHERE id=$1`, h.app)
				pgtest.Exec(t, db, `UPDATE workflows SET type='chat' WHERE app_id=$1`, h.app)
				path = "chat-messages"
				body["query"], body["response_mode"] = "Hello", "streaming"
			}
			rev := h.web("GET", "parameters", nil, 200)["connection_revision"]
			reject := func(status int, code string) {
				t.Helper()
				if r := h.web("POST", path, body, status); r["code"] != code {
					t.Fatal(r)
				}
			}
			reject(400, "connection_configuration_invalid")
			body["connection_revision"] = rev
			reject(400, "connection_required")
			body["connections"] = obj{"a": uuid.NewString()}
			reject(404, "connection_not_found")
			id := h.web("POST", "connections", obj{"connection_revision": rev, "node_id": "a", "credentials": obj{"key": secret}}, 201)["id"].(string)
			body["connections"] = obj{"a": id}
			if checked.Load() != 1 || invoked.Load() != 0 {
				t.Fatal("an unauthorized request reached the plugin")
			}
			if chat {
				// Force the very last insert to fail after the new conversation, message
				// and its selections have already been written inside the transaction.
				pgtest.Exec(t, db, `ALTER TABLE go_workflow_jobs ADD CONSTRAINT reject_queue_insert CHECK (false) NOT VALID`)
				reject(500, "internal_server_error")
				pgtest.Exec(t, db, `ALTER TABLE go_workflow_jobs DROP CONSTRAINT reject_queue_insert`)
				var leftovers int
				if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM workflow_runs WHERE app_id=$1)+(SELECT count(*) FROM messages WHERE app_id=$1)+(SELECT count(*) FROM conversations WHERE app_id=$1)+(SELECT count(*) FROM session_connections WHERE app_id=$1)`, h.app).Scan(&leftovers); err != nil || leftovers != 0 || invoked.Load() != 0 || checked.Load() != 2 {
					t.Fatal("non-atomic Chatflow admission", err, leftovers)
				}
			}
			before := checked.Load()
			frames := h.stream("POST", path, body)
			var finished obj
			for _, frame := range frames {
				if frame["event"] == "workflow_finished" {
					finished = frame["data"].(obj)
				}
			}
			if finished["status"] != "succeeded" || invoked.Load() != 2 || checked.Load() != before+3 {
				t.Fatal(finished, checked.Load(), invoked.Load())
			}
			if !chat && finished["outputs"].(obj)["result"] != "read" {
				t.Fatal(finished)
			}
			run := frames[0]["workflow_run_id"].(string)
			var stored string
			if err := db.QueryRow(t.Context(), `SELECT concat(r.connection_context,r.inputs,r.outputs, (SELECT string_agg(concat(n.inputs,n.outputs,n.process_data,n.execution_metadata),'') FROM workflow_node_executions n WHERE n.workflow_run_id=r.id)) FROM workflow_runs r WHERE r.id=$1`, run).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(frames)
			if strings.Contains(stored, secret) || strings.Contains(string(encoded), secret) || strings.Contains(string(encoded), id) || !strings.Contains(stored, id) {
				t.Fatal("connection reference or credential crossed its visibility boundary")
			}
			if chat {
				session := frames[0]["conversation_id"].(string)
				cfg := h.web("GET", "connections/configuration?conversation_id="+session, nil, 200)
				if cfg["connections"].(obj)["a"].(obj)["id"] != id {
					t.Fatal(cfg)
				}
				if defaults := h.web("GET", "connections/configuration", nil, 200); len(defaults["connections"].(obj)) != 0 {
					t.Fatal(defaults)
				}
				body["conversation_id"] = session
				body["connections"] = obj{}
				reject(400, "connection_required")
				body["connections"] = nil
				reject(400, "connection_required")
				delete(body, "connections")
				body["response_mode"] = "blocking"
				if v := h.web("POST", path, body, 200); v["answer"] != "read" || v["conversation_id"] != session || invoked.Load() != 4 {
					t.Fatal(v, invoked.Load())
				}
			} else {
				h.request("POST", "/v1/workflows/run", "application/json", strings.NewReader(`{"inputs":{},"user":"guest","response_mode":"blocking"}`), true, 403)
			}
		})
	}
}
