package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func enableExternal(f *fixture, handler http.HandlerFunc) *httptest.Server {
	f.t.Setenv("EXTERNAL_AGENTS_ENABLED", "true")
	f.auth.Config.ExternalAgents = config.LoadFromEnv().ExternalAgents
	peer := httptest.NewTLSServer(handler)
	f.t.Cleanup(peer.Close)
	client := peer.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	f.apps.ExternalGateway = &adapter.ExternalGateway{Client: client}
	return peer
}

func externalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestExternalSaveAndReconnect(t *testing.T) {
	f := setup(t)
	const base = "/external-agents"
	const token = "synthetic.bearer-token"
	var fetches atomic.Int32
	var version atomic.Int32
	peer := enableExternal(f, func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		if r.Method != "GET" || r.Header.Get("A2A-Version") != "1.0" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("invalid verification request")
		}
		if r.URL.Path != "/.well-known/agent-card.json" && r.URL.Path != "/a2a/extendedAgentCard" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"name":"测试 Agent","description":"v%d","version":"1","supportedInterfaces":[{"protocolBinding":"HTTP+JSON","protocolVersion":"1.0","url":"https://%s/a2a"}],
  "capabilities":{"extendedAgentCard":true},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[],
  "securitySchemes":{"key":{"httpAuthSecurityScheme":{"scheme":"bearer"}}},"securityRequirements":[{"schemes":{"key":{}}}],"signatures":[{"private":"%s"}]}`, version.Load(), r.Host, token)
	})
	verify := map[string]any{"endpoint": peer.URL + "/app", "auth_type": "bearer", "credential_action": "replace", "credential": token}
	proof := f.call("POST", base+"/verify", externalJSON(verify), 200)
	if proof["auth_check"] != "passed_for_read_endpoint" || strings.Contains(externalJSON(proof), token) || fetches.Load() != 2 {
		t.Fatal("failed to verify protected reads")
	}
	payload := map[string]any{"verification_id": proof["verification_id"], "idempotency_key": "k1", "metadata": map[string]any{"role": "writer", "name": "Agent One"}}
	op := f.call("POST", base, externalJSON(payload), 201)
	if op["kind"] != "create" || op["result"].(map[string]any)["changed"] != true {
		t.Fatal(op)
	}
	again := f.call("POST", base, externalJSON(payload), 201)
	if again["id"] != op["id"] || fetches.Load() != 2 {
		t.Fatal(again)
	}
	if v := f.call("GET", "/external-agent-operations/"+op["id"].(string), "", 200); v["resource_id"] != op["resource_id"] {
		t.Fatal(v)
	}
	delete(payload, "metadata")
	f.call("POST", base, externalJSON(payload), 409)
	payload["idempotency_key"] = "k2"
	f.call("POST", base, externalJSON(payload), 400)
	id := op["resource_id"].(string)
	rev := op["result"].(map[string]any)["connection_revision_id"].(string)
	path := base + "/" + id
	var sealed string
	if err := f.db.QueryRow(t.Context(), "SELECT credential_ciphertext FROM external_agent_connection_revisions WHERE tenant_id=$1 AND id=$2", f.tenant, rev).Scan(&sealed); err != nil || sealed == "" || strings.Contains(sealed, token) {
		t.Fatal("expected an encrypted workspace credential", err)
	}
	detail := f.call("GET", path, "", 200)
	if strings.Contains(externalJSON(detail), token) || strings.Contains(externalJSON(detail), sealed) {
		t.Fatal("exposed stored credential")
	}
	if strings.Contains(externalJSON(detail), "securitySchemes") || strings.Contains(externalJSON(detail), "securityRequirements") {
		t.Fatal("connection detail must use only display fields")
	}
	f.call("PUT", path+"/enabled", `{"enabled":false}`, 200)
	f.call("PUT", path+"/tracing", `{"enabled":true}`, 400)
	f.call("PATCH", path+"/info", `{"changes":{"name":"Revision 2","icon":"a","icon_type":"image"},"expected_revision":1}`, 400)
	info := `{"changes":{"name":"Revision 2"},"expected_revision":1}`
	edited := f.call("PATCH", path+"/info", info, 200)
	if edited["metadata_revision"] != float64(2) || edited["enabled"] != false || edited["test_display_generation"] != float64(2) {
		t.Fatal(edited)
	}
	f.call("PATCH", path+"/info", info, 409)
	verify["agent_id"], verify["expected_connection_revision_id"], verify["credential_action"] = id, rev, "keep"
	delete(verify, "credential")
	verify["endpoint"] = "https://elsewhere.invalid"
	f.call("POST", base+"/verify", externalJSON(verify), 400)
	verify["endpoint"] = peer.URL + "/app"
	proof = f.call("POST", base+"/verify", externalJSON(verify), 200)
	if got := externalJSON(proof["warnings"]); got != `{"business":[],"technical":[]}` {
		t.Fatal("unchanged connection raised warnings", got)
	}
	payload["verification_id"], payload["expected_revision_id"] = proof["verification_id"], rev
	reconnect := f.call("PUT", path+"/connection", externalJSON(payload), 200)["result"].(map[string]any)
	if reconnect["changed"] != false || reconnect["connection_revision_id"] != rev {
		t.Fatal(reconnect)
	}
	version.Store(1)
	proof = f.call("POST", base+"/verify", externalJSON(verify), 200)
	if !strings.Contains(externalJSON(proof["warnings"]), "agent_info_changed") {
		t.Fatal(proof["warnings"])
	}
	payload["verification_id"], payload["idempotency_key"] = proof["verification_id"], "k3"
	reconnect = f.call("PUT", path+"/connection", externalJSON(payload), 200)["result"].(map[string]any)
	if reconnect["changed"] != true || reconnect["connection_revision_id"] == rev || reconnect["metadata_revision"] != float64(3) {
		t.Fatal(reconnect)
	}
	asset := f.call("GET", path, "", 200)["asset"].(map[string]any)
	if asset["name"] != "Revision 2" || asset["description"] != "v1" {
		t.Fatal(asset)
	}
	f.call("POST", base+"/verify", externalJSON(verify), 409)
	f.call("PUT", path+"/connection", externalJSON(payload), 200)
	f.call("DELETE", path, "", 204)
	f.call("DELETE", path, "", 204)
	f.call("GET", path, "", 404)
}

func TestExternalVerificationFailures(t *testing.T) {
	f := setup(t)
	const base = "/external-agents"
	f.call("POST", base+"/verify", "{}", 503)
	f.call("POST", base, "{}", 503)
	var status atomic.Int32
	peer := enableExternal(f, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if status.Load() == 0 {
			fmt.Fprint(w, `{"name":"broken","private_value":"untrusted"}`)
			return
		}
		w.WriteHeader(int(status.Load()))
		fmt.Fprint(w, "untrusted")
	})
	body := externalJSON(map[string]string{"endpoint": peer.URL, "auth_type": "none"})
	for code, want := range map[int32]string{0: "invalid_agent_card", 401: "authentication_failed", 403: "authentication_failed", 429: "connection_failed", 503: "connection_failed"} {
		status.Store(code)
		doc := f.call("POST", base+"/verify", body, 400)
		if doc["code"] != "verification_failed" || doc["details"].(map[string]any)["reason"] != want || strings.Contains(externalJSON(doc), "untrusted") || strings.Contains(externalJSON(doc), "private_value") {
			t.Fatal(doc)
		}
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1 AND account_id=$2", f.tenant, f.account)
	f.call("POST", base+"/verify", body, 403)
	f.call("POST", base, externalJSON(map[string]string{"verification_id": uuid.NewString(), "idempotency_key": "denied"}), 403)
	f.call("GET", base, "", 200)
	var count int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM external_agent_verifications").Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
}
