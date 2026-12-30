package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) enableLifecycle() {
	d.env = append(d.env, "KNOWLEDGE_FS_LIFECYCLE_WORKER_ENABLED=true", "KNOWLEDGE_FS_INTEGRATED_PROVISION_READY=true", "KNOWLEDGE_FS_LEGACY_ACL_FREEZE_READY=true", "KNOWLEDGE_FS_LIFECYCLE_POLL_INTERVAL_SECONDS=1")
}

// Captured from the release's KnowledgeFSControlSpaceCommandService with
// test_lifecycle_saga._provision_intent and a tenant-specific provisioning key.
func pythonSpaceCommand(t *testing.T, db *pgxpool.Pool) (string, string) {
	t.Helper()
	raw, err := os.ReadFile("testdata/knowledge/provision.json")
	if err != nil {
		t.Fatal(err)
	}
	var data map[string][]object
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	control := data["knowledge_fs_control_spaces"][0]
	tenant, owner := control["tenant_id"].(string), control["owner_account_id"].(string)
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'imported')`, tenant)
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Owner','imported@example.org','active')`, owner)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')`, tenant, owner)
	for _, table := range []string{"knowledge_fs_control_spaces", "knowledge_fs_control_space_permissions", "knowledge_fs_authorization_revisions", "knowledge_fs_external_access_policies", "knowledge_fs_lifecycle_outbox"} {
		pgtest.Exec(t, db, "INSERT INTO "+table+" SELECT * FROM json_populate_recordset(NULL::"+table+", $1::json -> $2::text)", string(raw), table)
	}
	return tenant, control["id"].(string)
}

func TestKnowledgeFSLifecycle(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, control := pythonSpaceCommand(t, db)
	remote, command, grant := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var create, revoke, remove atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/knowledge-spaces" {
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		var body object
		if r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("invalid request", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/internal/knowledge-spaces/provision":
			if body["idempotencyKey"] != "dify:"+tenant+":technical-space" || body["name"] != "Technical space" || body["embeddingProfile"].(object)["model"] != "text-embedding-3-small" || body["retrievalProfile"].(object)["topK"] != float64(10) || len(body) != 5 {
				t.Error(body)
			}
			if create.Add(1) == 1 {
				w.WriteHeader(503)
				_, _ = w.Write([]byte(`{"error":"private response"}`))
				return
			}
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(object{"tenantId": tenant, "id": remote, "slug": "technical-space", "revision": 2})
		case "/internal/capability-grants/" + grant + "/revoke":
			if body["knowledgeSpaceId"] != remote || body["eventId"] != command || body["revokeSequence"] != float64(9) {
				t.Error(body)
			}
			_ = json.NewEncoder(w).Encode(object{"state": "revoked", "applied": false, "highestRevokeSequence": 7 + revoke.Add(1)})
		case "/internal/knowledge-spaces/" + remote + "/delete":
			if body["controlSpaceId"] != control || body["expectedRevision"] != float64(2) {
				t.Error(body)
			}
			if remove.Add(1) == 1 {
				w.WriteHeader(202)
				_, _ = w.Write([]byte(`{"phase":"accepted","revision":3}`))
				return
			}
			_, _ = w.Write([]byte(`{"phase":"completed","revision":3}`))
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	d.enableLifecycle()
	wait := func(kind, status, code string) {
		t.Helper()
		d.await(kind+"/"+status, func() bool {
			var ok bool
			err := db.QueryRow(t.Context(), `SELECT status=$2 AND coalesce(last_error_code,'')=$3 AND coalesce(last_error_message,'') NOT LIKE '%private%' AND lease_owner IS NULL
 FROM knowledge_fs_lifecycle_outbox WHERE control_space_id=$1 AND operation=$4`, control, status, code, kind).Scan(&ok)
			return err == nil && ok
		})
	}
	wake := func() {
		pgtest.Exec(t, db, `UPDATE knowledge_fs_lifecycle_outbox SET next_attempt_at=now() WHERE status='retry' AND control_space_id=$1`, control)
	}
	stop := d.start("worker")
	wait("provision", "retry", "KNOWLEDGE_FS_HTTP_503")
	stop()
	wake()
	stop = d.start("worker")
	wait("provision", "succeeded", "")
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_lifecycle_outbox(tenant_id,control_space_id,operation_id,operation,idempotency_key,command_payload,expected_control_space_version)
 VALUES($1,$2,$3,'revoke','cmd',json_build_object('schema_version',1,'idempotency_key','cmd','expected_revision',2,'knowledge_space_id',$4::text,'grant_id',$5::text,'event_id',$3::uuid::text,'reason_code','permission_revoked','revoke_sequence',9),1)`, tenant, control, command, remote, grant)
	wait("revoke", "retry", "REMOTE_REVOKE_WATERMARK_LAG")
	wake()
	wait("revoke", "succeeded", "")
	stop()
	pgtest.Exec(t, db, `WITH d AS (UPDATE knowledge_fs_control_spaces SET state='deleting',lifecycle_operation_id=gen_random_uuid(),resource_version=resource_version+1 WHERE id=$1 RETURNING *)
 INSERT INTO knowledge_fs_lifecycle_outbox(tenant_id,control_space_id,operation_id,operation,idempotency_key,command_payload,expected_control_space_version)
 SELECT tenant_id,id,lifecycle_operation_id,'delete','clean',json_build_object('schema_version',1,'idempotency_key','clean','expected_revision',knowledge_space_revision,'knowledge_space_id',knowledge_space_id,'provisioning_key',provisioning_key),resource_version FROM d`, control)
	// Cleanup must continue while the public product surface is disabled.
	d.env = append(d.env, "KNOWLEDGE_FS_ENABLED=false")
	d.start("worker")
	wait("delete", "retry", "REMOTE_DELETION_PENDING")
	wake()
	wait("delete", "succeeded", "")
	var done bool
	err := db.QueryRow(t.Context(), `SELECT state='deleted' AND knowledge_space_revision=3 AND deletion_irreversible_at IS NOT NULL AND resource_version=3 FROM knowledge_fs_control_spaces WHERE id=$1`, control).Scan(&done)
	if err != nil || !done || create.Load() != 2 || revoke.Load() != 2 || remove.Load() != 2 {
		t.Fatal(err, done, create.Load(), revoke.Load(), remove.Load())
	}
}
