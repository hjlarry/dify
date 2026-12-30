package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeSourceConfiguration(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote, source, connection := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const at = "2026-05-01T08:00:00Z"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		path, ok := strings.CutPrefix(r.URL.Path, "/knowledge-spaces/"+remote)
		var body object
		if !ok || json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Idempotency-Key") != "" {
			t.Error(r.URL)
		}
		detail := object{"id": source, "name": "Wiki", "type": "web", "uri": "https://source.test", "metadata": object{}, "permissionScope": []string{}, "knowledgeSpaceId": remote, "version": 2, "status": "disabled", "createdAt": at, "updatedAt": at}
		conn := object{"id": connection, "name": "Demo", "providerId": "web", "authKind": "endpoint", "configuration": object{}, "scopes": []string{}, "knowledgeSpaceId": remote, "version": 2, "status": "active", "createdAt": at, "updatedAt": at}
		out := detail
		switch r.Method + " " + path {
		case "POST /source-connections":
			credentials, _ := body["credentials"].(object)
			if body["providerId"] != "web" || body["configuration"] == nil || credentials == nil {
				t.Error("invalid connection envelope")
			}
			switch body["authKind"] {
			case "endpoint":
				if len(credentials) > 0 {
					t.Error("unexpected service credential")
				}
			case "api-key":
				if credentials["token"] != "local-value" {
					t.Error("missing Console credential")
				}
			default:
				t.Error("invalid auth kind")
			}
			out = conn
		case "POST /source-connections/" + connection + "/refresh":
			if len(body) != 1 || body["expectedVersion"] != float64(1) {
				t.Error(body)
			}
			out = conn
		case "POST /sources":
			if body["connectionId"] != connection || body["metadata"] == nil || body["permissionScope"] == nil {
				t.Error(body)
			}
		case "PATCH /sources/" + source:
			if len(body) != 3 || body["providerParameters"] == nil || body["expectedVersion"] != float64(1) || body["syncAfterUpdate"] != true {
				t.Error(body)
			}
		default:
			t.Error(path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "spaces/" + control
	d.JSON("PUT", "knowledge-fs/"+root+"/external-access", object{"service_api_enabled": true, "agent_enabled": false, "workflow_enabled": false}, 200)
	key := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	connections := root + "/source-connections"
	sources := root + "/sources"
	secret := object{"provider_id": "web", "name": "Demo", "auth_kind": "api-key", "credentials": object{"token": "local-value"}}
	d.spaceRequest(key, "POST", connections, secret, "", 400)
	d.spaceRequest(key, "POST", connections, object{"providerId": "web", "name": "Demo", "credentials": secret["credentials"]}, "", 400)
	for _, extra := range []object{{"credentials": object{}}, {"permissionScope": []string{"reader"}}, {"metadata": object{"syncPolicy": "daily"}}} {
		extra["type"], extra["name"], extra["uri"] = "web", "Wiki", "https://source.test"
		d.spaceRequest(key, "POST", sources, extra, "", 400)
	}
	d.spaceRequest("", "POST", sources, object{"type": "web", "name": "Wiki", "uri": "https://source.test", "connectionId": connection, "credentials": object{}}, "", 400)
	for _, bad := range []object{{"expectedVersion": 1}, {"metadata": object{"parameters": true}}, {"metadata": object{"syncPolicy": "daily"}}, {"providerParameters": object{"": 1}}, {"syncPolicy": object{}}, {"syncAfterUpdate": true}} {
		d.spaceRequest(key, "PATCH", sources+"/"+source, bad, "", 400)
	}
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	for _, token := range []string{"", key} {
		body := secret
		if token != "" {
			body = object{"name": "Demo", "providerId": "web"}
		}
		if row := d.spaceRequest(token, "POST", connections, body, "", 201); row["id"] != connection || row["credentials"] != nil {
			t.Fatal(row)
		}
		d.spaceRequest(token, "POST", connections+"/"+connection+"/refresh", object{"expected_version": 1}, "", 200)
		d.spaceRequest(token, "POST", sources, object{"type": "web", "name": "Wiki", "uri": "https://source.test", "connection_id": connection}, "", 201)
	}
	d.spaceRequest(key, "PATCH", sources+"/"+source, object{"expected_version": 1, "provider_parameters": object{"page": 2}, "sync_after_update": true}, "", 200)
	if calls.Load() != 7 {
		t.Fatal(calls.Load())
	}
}
