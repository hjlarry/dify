package apidocs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWorkspaceEngineDocumentation(t *testing.T) {
	for _, dual := range []bool{false, true} {
		mux := http.NewServeMux()
		Register(mux, true, "/docs", true, dual)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/console/api/openapi.json", nil))
		var spec struct {
			Paths      map[string]map[string]json.RawMessage
			Components struct {
				Schemas map[string]struct{ Properties map[string]json.RawMessage }
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
			t.Fatal(err)
		}
		ops := spec.Paths["/workspaces/current/engine-preference"]
		fields := spec.Components.Schemas["ConsoleFeatureResponse"].Properties
		if (ops["get"] != nil) != dual || (ops["put"] != nil) != dual ||
			(fields["enable_workflow_v2_studio"] != nil) != dual || fields["end_user_auth_enabled"] == nil ||
			spec.Paths["/features"]["get"] == nil || spec.Paths["/internal/engine-route"] != nil {
			t.Fatalf("unexpected console schema for dual=%v", dual)
		}
	}
}
