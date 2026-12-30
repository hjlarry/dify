package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestKnowledgeSpaceSettings(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var draft, partial atomic.Bool
	var reads, writes atomic.Int32
	id := uuid.NewString()
	profileModel := object{"model": "model", "pluginId": "langgenius/demo", "provider": "demo"}
	profile := object{"defaultMode": "fast", "reasoningModel": profileModel, "rerank": object{"enabled": true, "model": profileModel}, "topK": 6, "scoreThreshold": object{"enabled": false}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error(r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		revisions := object{"retrieval": 3, "embedding": 2}
		if draft.Load() {
			revisions = object{}
		} else if partial.Load() {
			delete(revisions, "retrieval")
		}
		settings := object{"configurationState": "active", "activeProfileAvailable": true, "activeProfileRevisions": revisions, "revision": 11,
			"capabilities": object{"deep": false, "query": true, "index": true, "ingest": true, "sourceSync": true, "research": false}, "embedding": nil, "retrieval": profile, "issues": []any{}}
		migration := object{"id": id, "knowledgeSpaceId": remote, "changedKind": "retrieval", "checkpoint": "queued", "runState": "queued", "rebuildScope": "clone-publication", "createdAt": "2026-01-01T12:30:00Z", "updatedAt": "2026-01-01T12:30:00Z"}
		var raw, out object
		if r.Method != "GET" {
			writes.Add(1)
			if json.NewDecoder(r.Body).Decode(&raw) != nil {
				t.Error("settings request")
			}
		}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/knowledge-spaces/"+remote) {
		case "GET /product-settings":
			reads.Add(1)
			out = settings
		case "PATCH /product-settings":
			if raw["expectedRevision"] != 11.0 || raw["embedding"].(object)["pluginId"] != profileModel["pluginId"] || raw["retrieval"].(object)["topK"] != 6.0 {
				t.Error(raw)
			}
			settings["revision"] = 12
			out = settings
		case "PUT /embedding-profile":
			if raw["pluginId"] != profileModel["pluginId"] || len(raw) != 3 {
				t.Error(raw)
			}
			out = profileModel
		case "PUT /retrieval-profile":
			if raw["expectedRevision"] != 3.0 || raw["profile"].(object)["scoreThreshold"].(object)["stage"] != "mode-final" {
				t.Error(raw)
			}
			w.WriteHeader(202)
			out = migration
		case "GET /profile-migrations/" + id:
			out = migration
		default:
			t.Error(r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	d.cutoverSpaces(db)
	root := "knowledge-fs/spaces/" + control

	d.JSON("PUT", root+"/external-access", object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": true, "personal_agent_enabled": false}, 200)
	datasetKey := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	v1 := "/v1/" + root

	base := "spaces/" + control
	_ = v1
	path := base + "/settings"

	for _, token := range []string{"", datasetKey} {
		patch := func(raw object, status int) object {
			t.Helper()
			return d.spaceRequest(token, "PATCH", path, raw, "", status)
		}
		got := d.spaceRequest(token, "GET", path, nil, "", 200)
		if got["active_profile_revisions"].(object)["retrieval"] != 3.0 {
			t.Fatal(got)
		}
		count := reads.Load()
		patch(object{"expected_revision": 11}, 400)
		patch(object{"expectedRevision": 11, "retrieval": object{"defaultMode": "fast", "topK": 6, "reasoningModel": profileModel, "rerank": object{"enabled": false}, "scoreThreshold": object{"enabled": false}}}, 400)
		if reads.Load() != count {
			t.Fatal("accepted an invalid settings request")
		}
		changed := writes.Load()
		conflict := patch(object{"expectedRevision": 9, "embedding": profileModel}, 409)
		if conflict["failure"].(object)["code"] != "KNOWLEDGE_SPACE_SETTINGS_REVISION_CONFLICT" {
			t.Fatal(conflict)
		}
		both := object{"expectedRevision": 11, "embedding": profileModel, "retrieval": profile}
		patch(both, 422)
		retrieval := object{"expected_revision": 11, "retrieval": profile}
		partial.Store(true)
		patch(retrieval, 503)
		partial.Store(false)
		if writes.Load() != changed {
			t.Fatal("unexpected write")
		}
		draft.Store(true)
		if row := patch(both, 200); row["settings"].(object)["revision"] != 12.0 || row["migration"] != nil {
			t.Fatal(row)
		}
		draft.Store(false)
		count = reads.Load()
		if row := patch(object{"expectedRevision": 11, "embedding": profileModel}, 200); row["migration"] != nil || reads.Load() != count+2 {
			t.Fatal(row, reads.Load())
		}
		status := 200
		if token != "" {
			status = 202
		}
		if row := patch(retrieval, status); row["migration"].(object)["id"] != id || row["settings"].(object)["revision"] != 11.0 {
			t.Fatal(row)
		}
		if row := d.spaceRequest(token, "GET", path+"/migrations/"+id, nil, "", 200); row["run_state"] != "queued" {
			t.Fatal(row)
		}
	}
}
