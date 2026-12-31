package conversation_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (h *host) inspectFiles(reference string, validate func(obj)) *atomic.Int32 {
	h.t.Helper()
	var calls atomic.Int32
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var b obj
		if json.NewDecoder(r.Body).Decode(&b) != nil || !strings.HasPrefix(b["backend_binding_ref"].(string), "binding-") {
			h.t.Error(b)
			w.WriteHeader(400)
			return
		}
		if b["path"] == "missing" {
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(obj{"detail": obj{"code": "not_in_workspace", "message": "No file"}})
			return
		}
		switch r.URL.Path {
		case "/execution-bindings/files/list":
			_ = json.NewEncoder(w).Encode(obj{"path": b["path"], "entries": []obj{{"name": "guide.txt", "type": "file", "size": 3}}, "truncated": false})
		case "/execution-bindings/files/read":
			_ = json.NewEncoder(w).Encode(obj{"path": b["path"], "size": 3, "text": "abc", "binary": false, "truncated": false})
		case "/execution-bindings/files/download":
			validate(b["execution_context"].(obj))
			_ = json.NewEncoder(w).Encode(obj{"reference": reference})
		default:
			h.t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	return &calls
}

func TestConsoleAgentSandbox(t *testing.T) {
	for _, kind := range []string{"build_draft", "conversation"} {
		t.Run(kind, func(t *testing.T) {
			h := newHost(t, greeting)
			turn, c := h.debugCallback(kind == "build_draft", agentSoul)
			id := turn.Conversation
			if kind == "build_draft" {
				id = c.Snapshot
			}
			base := "agent/" + c.Agent + "/sandbox"
			q := "?caller_type=" + kind + "&caller_id=" + id
			if info := h.c.JSON("GET", base+q, nil, 200); len(info) != 1 || info["workspace_cwd"] != "." {
				t.Fatal(info)
			}
			h.c.JSON("GET", base+"/files"+q, nil, 503)
			ticket := h.fileRequest("upload", obj{"tenant_id": c.Tenant, "user_id": c.User, "user_from": "account", "filename": "guide.txt", "mimetype": "text/plain", "max_size": 3}, 200)
			upload := h.sendFile(ticket["upload_uri"].(string), "guide.txt", "text/plain", "abc", 201)
			calls := h.inspectFiles(upload["reference"].(string), func(v obj) {
				if v["agent_id"] != c.Agent || v["user_id"] != c.User || v["tenant_id"] != c.Tenant || v["app_id"] != turn.App || v["agent_config_version_id"] != c.Snapshot || v["agent_config_version_kind"] != c.Kind || v["invoke_from"] != "debugger" || v["agent_mode"] != "agent_app" || kind == "build_draft" && v["conversation_id"] != nil || kind == "conversation" && v["conversation_id"] != turn.Conversation {
					t.Error(v)
				}
			})
			if list := h.c.JSON("GET", base+"/files"+q, nil, 200); list["path"] != "." || len(list["entries"].([]any)) != 1 {
				t.Fatal(list)
			}
			if data := h.c.JSON("GET", base+"/files/read"+q+"&path=guide.txt", nil, 200); data["text"] != "abc" || data["path"] != "guide.txt" || data["binary"] != false {
				t.Fatal(data)
			}
			if failure := h.c.JSON("GET", base+"/files/read"+q+"&path=missing", nil, 404); failure["code"] != "not_in_workspace" || failure["message"] != "No file" {
				t.Fatal(failure)
			}
			body := obj{"caller_id": id, "caller_type": kind, "path": "guide.txt"}
			download := h.c.JSON("POST", base+"/files/download", body, 200)
			link, err := url.Parse(download["url"].(string))
			if err != nil || link.Query().Get("as_attachment") != "true" || !strings.HasPrefix(link.Path, "/files/tools/") {
				t.Fatal(download, err)
			}
			res := h.request("GET", link.RequestURI(), nil, 200)
			b, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if err != nil || string(b) != "abc" {
				t.Fatal(string(b), err)
			}
			h.c.JSON("GET", base+"/files/read"+q, nil, 422)
			h.c.JSON("GET", base+"/files?caller_type="+kind+"&caller_id="+uuid.NewString(), nil, 404)
			if kind == "build_draft" {
				h.exec("UPDATE agent_config_drafts SET account_id=$1 WHERE id=$2", uuid.NewString(), id)
			} else {
				h.exec("UPDATE conversations SET from_account_id=$1 WHERE id=$2", uuid.NewString(), id)
			}
			if failure := h.c.JSON("POST", base+"/files/download", body, 404); failure["code"] != "no_active_binding" {
				t.Fatal(failure)
			}
			if calls.Load() != 4 {
				t.Fatal(calls.Load())
			}
		})
	}
}

func TestConsoleWorkflowSandbox(t *testing.T) {
	h := newHost(t, greeting)
	turn, err := h.s.Chatflow(t.Context(), h.req)
	if err != nil {
		t.Fatal(err)
	}
	scope := run.AgentScope{Owner: run.RunOwner{Run: turn.Run, Conversation: turn.Conversation}, Execution: uuid.NewString(), Node: "agent", Continue: true, Generation: uuid.NewString(), Branch: strings.Repeat("a", 64)}
	session := run.AgentSession{Scope: scope, Participant: uuid.NewString(), Workspace: uuid.NewString(), Binding: uuid.NewString(), Agent: uuid.NewString(), SnapshotID: uuid.NewString()}
	owner := scope.Workspace(session.Binding)
	h.exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref)
      VALUES($1,$2,$3,$4,$5,$6,'backend-private')`, session.Workspace, turn.Tenant, turn.App, owner.OwnerType, owner.OwnerID, owner.Key)
	h.exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref)
      VALUES($1,$2,$3,$4,$5,$6,'snapshot','binding-reference')`, session.Participant, turn.Tenant, turn.App, session.Workspace, session.Agent, session.SnapshotID)
	data, _ := json.Marshal(session.Process())
	h.exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,"index",node_id,node_type,title,status,created_by_role,created_by,process_data,agent_workspace_binding_id)
      VALUES ($1,$2,$3,$4,'workflow-run',$5,2,'agent','agent','Agent','succeeded',$6,$7,$8,$9)`, scope.Execution, turn.Tenant, turn.App, h.version, turn.Run, turn.Role, turn.User, string(data), session.Participant)
	calls := h.inspectFiles(engine.FileReference(uuid.NewString()), func(v obj) {
		if v["agent_mode"] != "workflow_run" || v["workflow_run_id"] != turn.Run || v["node_execution_id"] != scope.Execution || v["node_id"] != scope.Node || v["conversation_id"] != nil || v["agent_id"] != session.Agent || v["agent_config_version_id"] != session.SnapshotID || v["user_id"] != h.c.Account {
			t.Error(v)
		}
	})
	base := "apps/" + turn.App + "/workflow-runs/" + turn.Run + "/agent-nodes/agent/sandbox/files"
	q := "?node_execution_id=" + scope.Execution
	if list := h.c.JSON("GET", base+q+"&path=result", nil, 200); list["path"] != "result" {
		t.Fatal(list)
	}
	h.c.JSON("GET", base+"/read"+q+"&path=result.txt", nil, 200)
	if fail := h.c.JSON("POST", base+"/download", obj{"node_execution_id": scope.Execution, "path": "result.txt"}, 502); fail["code"] != "binding_file_download_unavailable" {
		t.Fatal(fail)
	}
	for _, id := range []string{scope.Execution, turn.Run, turn.App, "/agent/"} {
		replace := uuid.NewString()
		if id == "/agent/" {
			replace = "/other/"
		}
		h.c.JSON("GET", strings.Replace(base+q, id, replace, 1), nil, 404)
	}
	h.exec(`UPDATE agent_workspaces SET owner_scope_key='wrong' WHERE id=$1`, session.Workspace)
	h.c.JSON("GET", base+q, nil, 404)
	h.exec(`UPDATE agent_workspaces SET owner_scope_key=$1 WHERE id=$2`, owner.Key, session.Workspace)
	h.exec(`UPDATE workflow_node_executions SET process_data=(process_data::jsonb-'agent_session_branch')::text WHERE id=$1`, scope.Execution)
	h.c.JSON("GET", base+q, nil, 404)
	h.exec(`UPDATE workflow_node_executions SET process_data=$1 WHERE id=$2`, string(data), scope.Execution)
	h.exec(`UPDATE agent_workspace_bindings SET status='retired' WHERE id=$1`, session.Participant)
	h.c.JSON("GET", base+q, nil, 404)
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}
