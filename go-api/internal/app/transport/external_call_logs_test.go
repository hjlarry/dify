package transport_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
func TestExternalAgentCallLogs(t *testing.T) {
	h := newExternalCallHost(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/a2a+json")
		fmt.Fprintf(w, `{"task":{"id":"%s","status":{"state":"TASK_STATE_COMPLETED"},"metadata":{"usage":{"totalTokens":11},%q:{"trace_id":"test","steps":[{"step_id":"a","name":"first","start_time":"2026-01-01T00:00:00Z","status":"ok","step_action":{"tool_invocation":{"tool_name":"sample","request":{"password":"private","name":"ordinary"}}}},{"step_id":"b","name":"second","start_time":"2026-01-01T00:00:01Z","parent_step_id":"a"}]}},"artifacts":[{"artifactId":"output","parts":[{"text":"ok"}]}]}}`, uuid.NewString(), domain.ExternalTraceMetadata)
	})
	ctx := t.Context()
	p := h.parent
	pgtest.Exec(t, h.db, `UPDATE external_agent_connection_revisions SET capabilities='{"traceability_supported":true}' WHERE tenant_id=$1`, p.Tenant)
	pgtest.Exec(t, h.db, `UPDATE external_agent_heads SET tracing_enabled=true WHERE tenant_id=$1`, p.Tenant)
	path := h.draftCallLog()
	dispatch := func(name string, trace, capture bool) string {
		t.Helper()
		pgtest.Exec(t, h.db, `UPDATE agent_call_parent_runs SET trace_capture_agent=$1,trace_capture_content=$2 WHERE id=$3`, trace, capture, p.ID)
		id := h.submit(name, "")
		h.turn(id)
		runExternal(h.fixture)
		if result := h.turn(id); result.Status != "succeeded" {
			t.Fatalf("status=%s reason=%s", result.Status, result.Reason)
		}
		return id
	}
	id := dispatch("capture", true, true)
	log := func(id, query string, status int) map[string]any {
		t.Helper()
		return h.call("GET", path+"call_id="+id+"&"+query, "", status)
	}
	read := func(id string) map[string]any {
		t.Helper()
		return log(id, "", 200)["detail"].(map[string]any)
	}
	viewer := identity.WithConsole(ctx, identity.ConsoleSubject{AccountID: p.User, Workspace: identity.Workspace{ID: p.Tenant, Role: "normal"}})
	if _, _, err := h.apps.ExternalCallTrace(viewer, domain.Scope{Tenant: p.Tenant, Agent: h.target.ID, Account: p.User}, id, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal("child log permission not enforced", err)
	}
	d := read(id)
	if d["internal_trace"].(map[string]any)["state"] != "available" || d["usage"] == nil {
		t.Fatal(d)
	}
	u := d["usage"].(map[string]any)
	if u["source"] != "external" || u["total_tokens"] != float64(11) || u["prompt_tokens"] != nil || u["completion_tokens"] != nil {
		t.Fatal(u)
	}
	summary := h.call("GET", path+"view=usage_summary", "", 200)["usage_summary"].(map[string]any)
	if summary["native_tokens"] != nil || summary["external_reported_tokens"] != float64(11) || summary["reported_executions"] != float64(1) {
		t.Fatal(summary)
	}
	page := log(id, "view=internal_trace&limit=1", 200)
	if page["detail"] != nil {
		t.Fatal("unexpected disclosure")
	}
	trace := page["trace"].(map[string]any)
	if trace["received_steps"] != float64(2) || trace["next_offset"] != float64(1) {
		t.Fatal(trace)
	}
	log(id, "view=internal_trace&revision=77", 409)
	log(id, "view=internal_trace_raw", 400)
	log(id, "view=internal_trace_raw&step_key=missing", 404)
	step := trace["steps"].([]any)[0].(map[string]any)
	q := "view=internal_trace_raw&step_key=" + url.QueryEscape(step["key"].(string))
	raw, _ := json.Marshal(log(id, q, 200)["raw"])
	if strings.Contains(string(raw), "private") || !strings.Contains(string(raw), "ordinary") {
		t.Fatal(string(raw))
	}
	limited := dispatch("metadata", true, false)
	log(limited, q, 403)
	untraced := dispatch("no trace", false, false)
	if d := read(untraced); d["internal_trace"].(map[string]any)["reason"] != "trace_not_requested" || d["usage"] == nil {
		t.Fatal(d)
	}
	log(untraced, q, 403)
	var count int
	if err := h.db.QueryRow(ctx, "SELECT count(*) FROM external_agent_trace_targets WHERE tenant_id=$1", p.Tenant).Scan(&count); err != nil || count != 0 {
		t.Fatal("inherited asset trace destinations", err)
	}
	pgtest.Exec(t, h.db, `UPDATE external_agent_invocations SET retention_expires_at=now()-interval '1 minute' WHERE id=$1`, id)
	log(id, q, 410)
	if d := read(id); d["internal_trace"].(map[string]any)["reason"] != "trace_expired" || d["usage"] != nil {
		t.Fatal(d)
	}
	pgtest.Exec(t, h.db, `UPDATE external_agent_invocations SET binding_epoch='other-context' WHERE id=$1`, limited)
	if d := read(limited); d["usage"] != nil || d["internal_trace"].(map[string]any)["reason"] != "trace_invocation_unavailable" {
		t.Fatal(d)
	}
	log(limited, "view=internal_trace", 404)
	summary = h.call("GET", path+"view=usage_summary", "", 200)["usage_summary"].(map[string]any)
	if summary["external_reported_tokens"] != float64(11) || summary["unknown_executions"] != float64(2) {
		t.Fatal(summary)
	}
	pgtest.Exec(t, h.db, `UPDATE external_agent_heads SET deleted_at=now() WHERE agent_id=$1`, h.target.ID)
	log(untraced, "view=internal_trace", 404)
}

func (h *externalCallHost) draftCallLog() string {
	t, p := h.t, h.parent
	pgtest.Exec(t, h.db, `UPDATE workflows SET version='draft' WHERE app_id=$1`, p.App)
	pgtest.Exec(t, h.db, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,node_execution_id)
	SELECT $1::uuid,tenant_id,id,workflow_id,'single-step',1,'caller','agent','Agent','running','account',$2,$1::uuid::text FROM apps WHERE id=$3`, p.Execution, p.User, p.App)
	path := "/apps/" + p.App + "/workflows/draft/nodes/caller/last-run/" + p.Execution + "/agent-calls?"
	return path
}
