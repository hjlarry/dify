package acceptance_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) cutoverSpaces(db *pgxpool.Pool) {
	t := d.T
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_workspace_cutover_ledgers(id,tenant_id,phase,freeze_at,cutover_at,product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,source_revision_watermark,applied_revision_watermark)
 VALUES(gen_random_uuid(),$1,'observing',now(),now(),true,true,true,true,'{}','{}')`, d.Tenant)
}

func (d *deployment) seedSpace(db *pgxpool.Pool, control, remote string) {
	t := d.T
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state) VALUES($1,$2,$3,$1::uuid::text,$4,'active')`, control, d.Tenant, d.Account, remote)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_authorization_revisions(id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence) VALUES(gen_random_uuid(),$1,$2,3,5,7,2,0)`, d.Tenant, control)
}

func TestOpenKnowledgeFiles(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cmd := strings.TrimPrefix(r.URL.Path, "/knowledge-spaces/"+remote+"/fs/")
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if len(parts) != 3 {
			t.Error("missing grant")
			w.WriteHeader(401)
			return
		}
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims object
		if json.Unmarshal(raw, &claims) != nil || claims["caller_kind"] != "interactive" || claims["action"] != "knowledge_fs."+cmd || claims["control_space_id"] != control || claims["trace_id"] != r.Header.Get("X-Trace-Id") || r.Method != "GET" {
			t.Error("wrong file grant")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		q := r.URL.Query()
		if q.Get("path") == "/knowledge/reject" {
			w.WriteHeader(409)
			_, _ = io.WriteString(w, `{"message":"private"}`)
			return
		}
		switch cmd {
		case "ls", "find":
			if cmd == "find" && (q.Get("metadataKey") != "tag" || q.Get("metadataValue") != "apple") {
				t.Error(q)
			}
			if cmd == "ls" && (q.Get("cursor") != "x+" || q.Get("limit") != "3") {
				t.Error(q)
			}
			_, _ = io.WriteString(w, `{"items":[],"path":"/knowledge","nextCursor":"n","truncated":false,"internal":1}`)
		case "tree":
			if q.Get("depth") != "3" {
				t.Error(q)
			}
			_, _ = io.WriteString(w, `{"root":{"metadata":{},"kind":"directory","name":"knowledge","path":"/knowledge"},"path":"/knowledge","truncated":true}`)
		case "grep":
			if q.Get("q") != "apple" || q.Get("timeoutMs") != "4000" {
				t.Error(q)
			}
			_, _ = io.WriteString(w, `{"matches":[],"path":"/knowledge","truncated":false}`)
		case "cat":
			if q.Get("limit") != "100" {
				t.Error(q)
			}
			_, _ = io.WriteString(w, `{"text":"apple","contentType":"text/plain","path":"/knowledge/a","truncated":false}`)
		case "stat":
			_, _ = io.WriteString(w, `{"metadata":{},"resourceType":"source","targetId":"x","path":"/sources/x"}`)
		case "diff":
			if q.Get("oldPath") != "/knowledge/a" || q.Get("newPath") != "/knowledge/b" || q.Get("semantic") != "true" {
				t.Error(q)
			}
			_, _ = io.WriteString(w, `{"mode":"word","newPath":"/knowledge/b","oldPath":"/knowledge/a","operations":[],"stats":{"insert":0,"delete":0,"equal":0}}`)
		default:
			t.Error("unexpected operation", cmd)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	d.enableSpaces(upstream.URL, spaceKey(t))
	stop := d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	root := openPrefix + "/workspaces/" + d.Tenant + "/knowledge-fs/knowledge-spaces/"
	path := root + control + "/fs:"
	d.json("", "GET", path+"ls", nil, 401)
	d.json(read, "POST", path+"diff", object{}, 403)
	d.json(token, "GET", path+"ls", nil, 412, map[string]string{"X-Dify-Catalog": "old"})
	d.json(token, "GET", root+uuid.NewString()+"/fs:ls?path=/knowledge", nil, 404)
	for _, bad := range []string{"ls", "ls?path=/bad", "cat?path=/knowledge/", "find?path=/knowledge&metadata_key=alone", "stat?path=/knowledge&page_size=9", "grep?path=/sources&text=%20", "tree?path=/knowledge&depth=9"} {
		d.json(read, "GET", path+bad, nil, 422)
	}
	d.json(read, "GET", path+"ls?path=/knowledge", nil, 503)
	d.cutoverSpaces(db)
	if calls.Load() != 0 {
		t.Fatal("forwarded unauthorized query")
	}
	page := d.json(read, "GET", path+"ls?path=/knowledge&page_token=x%2B&page_size=3", nil, 200)
	if page["next_page_token"] != "n" || page["has_more"] != true || page["internal"] != nil || page["data"] == nil {
		t.Fatal(page)
	}
	for _, op := range []string{"cat?path=/knowledge/a", "stat?path=/sources/x", "find?path=/knowledge&metadata_key=tag&metadata_value=apple", "grep?path=/knowledge&text=+apple+&timeout_ms=4000", "tree?path=/knowledge&depth=3"} {
		d.json(token, "GET", path+op, nil, 200)
	}
	stop()
	d.start("api")
	d.json(token, "POST", path+"diff", object{"old_path": "/knowledge/a", "new_path": "/knowledge/b", "include_semantic_summary": true}, 200)
	if x := d.json(token, "GET", path+"cat?path=/knowledge/reject", nil, 409); x["code"] != "knowledge_fs_conflict" || strings.Contains(fmt.Sprint(x), "private") {
		t.Fatal(x)
	}
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_external_access_policies(id,tenant_id,control_space_id,personal_agent_enabled) VALUES(gen_random_uuid(),$1,$2,false)`, d.Tenant, control)
	if x := d.json(read, "GET", path+"ls", nil, 403); x["code"] != "knowledge_base_agent_access_blocked" {
		t.Fatal(x)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=gen_random_uuid(),visibility='only_me' WHERE id=$1`, control)
	d.json(read, "GET", path+"ls", nil, 422)
	d.json(read, "GET", path+"ls?path=/knowledge", nil, 404)
	pgtest.Exec(t, db, `INSERT INTO knowledge_agent_workspace_settings(tenant_id,enabled,updated_by_account_id) VALUES($1,false,$2)`, d.Tenant, d.Account)
	if x := d.json(token, "POST", path+"diff", object{}, 403); x["code"] != "agent_access_disabled" || x["hint"] == nil {
		t.Fatal(x)
	}
	if calls.Load() != 8 {
		t.Fatalf("%d requests", calls.Load())
	}
}
