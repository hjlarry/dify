package transport

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestOpenRunInputs(t *testing.T) {
	tenant, app, account, user, version, session := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), "caller-session"
	for _, tc := range []struct {
		mode, route string
		draft       bool
		body        string
		status      int
		detail      string
	}{
		{"workflow", "workflow", false, `{"workflow_id":"` + version + `","inputs":{"n":1234567890123456789},"workspace_id":"` + uuid.NewString() + `"}`, 200, ""},
		{"workflow", "workflow", false, `{"user":"borrowed","response_mode":"blocking"}`, 422, "extra_forbidden"},
		{"workflow", "workflow", false, `{"inputs":null}`, 422, "dict_type"},
		{"workflow", "workflow", false, `{"attachments":[{}]}`, 422, `"loc":["attachments",0]`},
		{"workflow", "workflow", false, `{"files":{"x":{}}}`, 422, `"loc":["files","x","is-instance[FileStorage]"]`},
		{"workflow", "workflow", false, `{"workspace_id":"bad"}`, 422, "must be a valid UUID"},
		{"workflow", "workflow", false, `{"workflow_id":"bad"}`, 400, "Invalid workflow_id format"},
		{"workflow", "workflow", true, `{"workflow_id":"` + version + `"}`, 422, "extra_forbidden"},
		{"chat", "workflow", false, `{"inputs":[]}`, 422, "dict_type"},
		{"chat", "workflow", false, `{}`, 422, "app_mode_mismatch"},
		{"chat", "chat", false, `{}`, 422, "missing"},
		{"agent-chat", "chat", false, `{"query":" hi ","conversation_id":"  "}`, 200, ""},
		{"advanced-chat", "advanced-chat", false, `{"query":"   "}`, 422, "query must not be blank"},
		{"advanced-chat", "advanced-chat", false, `{"query":"hi","auto_generate_name":null}`, 422, "bool_type"},
		{"advanced-chat", "advanced-chat", false, `{"query":" hi ","workflow_id":"` + version + `","conversation_id":" ` + user + ` "}`, 200, ""},
		{"advanced-chat", "advanced-chat", true, `{"query":"hi","workflow_id":"x"}`, 422, "extra_forbidden"},
	} {
		actor := identity.OpenCaller{Account: account, App: &identity.OpenAppTarget{ServiceSubject: identity.ServiceSubject{TenantID: tenant, AppID: app, Mode: tc.mode}}}
		if tc.mode == "agent-chat" {
			actor.Account = ""
			actor.App.EndUserID = user
			actor.App.SessionID = session
		}
		u := openUploads{caller: actor, service: &datasets.Service{}}
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		req, ok := u.runRequest(w, r, tc.route, tc.draft)
		if ok != (tc.status == 200) || w.Code != tc.status || !strings.Contains(w.Body.String(), tc.detail) {
			t.Fatal(tc, w.Body.String())
		}
		if !ok {
			continue
		}
		if req.Tenant != tenant || req.App != app || req.Origin != "openapi" {
			t.Fatal("wrong target", req)
		}
		if tc.mode == "agent-chat" {
			if req.User != user || req.Role != "end-user" || req.Session != session || req.Conversation != "" {
				t.Fatal(req)
			}
		} else if req.User != account || req.Role != "account" || req.Session != account || req.Workflow != version {
			t.Fatal(req)
		}
		if tc.mode == "workflow" && req.Inputs["n"] != json.Number("1234567890123456789") {
			t.Fatal(req)
		}
		if tc.mode != "workflow" && (req.Query != "hi" || !req.AutoName) {
			t.Fatal(req)
		}
	}
}
