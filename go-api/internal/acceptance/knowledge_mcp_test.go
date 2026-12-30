package acceptance_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func spaceKey(t *testing.T) *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func (d *deployment) enableSpaces(url string, key *rsa.PrivateKey) {
	secret := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	d.env = append(d.env, "KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED=true", "KNOWLEDGE_FS_ENABLED=true", "KNOWLEDGE_FS_BASE_URL="+url, "KNOWLEDGE_FS_CAPABILITY_V2_ENABLED=true", "KNOWLEDGE_FS_CAPABILITY_V2_SIGNING_KID=test", "KNOWLEDGE_FS_CAPABILITY_V2_PRIVATE_KEY_PEM="+string(secret))
}

func TestKnowledgeMCPJourney(t *testing.T) {
	key := spaceKey(t)
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	var traces sync.Map
	kfs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
		if len(parts) != 3 {
			t.Error("missing capability")
			w.WriteHeader(401)
			return
		}
		signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
		digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature) != nil {
			t.Error("signature")
			w.WriteHeader(401)
			return
		}
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var claims object
		if json.Unmarshal(raw, &claims) != nil || claims["caller_kind"] != "interactive" || claims["control_space_id"] != control || claims["trace_id"] != r.Header.Get("X-Trace-Id") {
			t.Error("scope mismatch")
			w.WriteHeader(403)
			return
		}
		scope := []any{}
		resource := object{"type": "knowledge_space", "id": remote, "parent_id": nil}
		switch claims["action"] {
		case "knowledge_spaces.status.batch":
			scope = []any{remote}
			resource = object{"type": "namespace", "id": claims["namespace_id"], "parent_id": nil}
		case "documents.chunks.list", "logical_documents.read":
			resource = object{"type": "document", "id": "doc", "parent_id": remote}
		}
		if !reflect.DeepEqual(claims["content_scope_ids"], scope) || !reflect.DeepEqual(claims["resource"], resource) {
			t.Error("wrong resource")
			w.WriteHeader(403)
			return
		}
		if _, used := traces.LoadOrStore(claims["trace_id"], true); used {
			t.Error("reused capability")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/knowledge-spaces/product-summaries/batch":
			body, _ := io.ReadAll(r.Body)
			if string(body) != fmt.Sprintf(`{"knowledgeSpaceIds":[%q]}`, remote) || claims["action"] != "knowledge_spaces.status.batch" {
				t.Error("batch request")
			}
			fmt.Fprintf(w, `{"items":[{"knowledgeSpaceId":%q,"name":"项目文档","description":"目录","slug":"manual","revision":1}]}`, remote)
		case "/knowledge-spaces/" + remote + "/retrieval-tests":
			var req object
			if json.NewDecoder(r.Body).Decode(&req) != nil || req["query"] != "query" || req["includeText"] != true || claims["action"] != "queries.retrieval_test" {
				t.Error("retrieval request")
			}
			if req["mode"] == "research" {
				w.WriteHeader(503)
				io.WriteString(w, `{"error":"private diagnostic"}`)
				return
			}
			io.WriteString(w, `{"items":[{"nodeId":"n","score":0.90812,"sources":["dense"],"projectionIds":[],"text":"证据<&>","citation":{"documentAssetId":"asset","documentVersion":7,"logicalDocumentId":"doc","artifactHash":"abc","sectionPath":["正文"]}}],"metrics":{"totalMs":5},"mode":"fast","traceId":"t"}`)
		case "/knowledge-spaces/" + remote + "/logical-documents/doc":
			if claims["action"] != "logical_documents.read" {
				t.Error("document request")
			}
			fmt.Fprintf(w, `{"knowledgeSpaceId":%q,"id":"doc","status":"ready","title":"手册","createdAt":"2026-01-01T00:00:01Z","updatedAt":"2026-01-01T00:00:02Z","rowVersion":1,"userMetadata":{},"active":{"documentAssetId":"asset","documentId":"doc","knowledgeSpaceId":%q,"mimeType":"text/plain","revision":7,"sizeBytes":8}}`, remote, remote)
		case "/knowledge-spaces/" + remote + "/documents/doc/revisions/7/chunks":
			if claims["action"] != "documents.chunks.list" {
				t.Error("chunks request")
			}
			fmt.Fprintf(w, `{"items":[{"id":"p","knowledgeSpaceId":%q,"documentId":"doc","documentRevision":7,"enabled":true,"text":"passage"}],"nextCursor":"c"}`, remote)
		default:
			t.Errorf("unexpected operation %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer kfs.Close()
	d.enableSpaces(kfs.URL, key)
	stop := d.start("api")
	d.Login()
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_control_spaces(id,tenant_id,owner_account_id,provisioning_key,knowledge_space_id,state) VALUES($1,$2,$3,'seed',$4,'active')`, control, d.Tenant, d.Account, remote)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_authorization_revisions(id,tenant_id,control_space_id,membership_epoch,space_acl_epoch,external_access_epoch,content_policy_revision,revoke_sequence) VALUES(gen_random_uuid(),$1,$2,3,5,7,2,0)`, d.Tenant, control)
	const base = "knowledge-fs/agent-access"
	issued := d.JSON("POST", base+"/tokens", object{"name": "Local MCP", "knowledge_base_ids": []string{control}}, 201)
	token := issued["token"].(string)
	path := "/mcp/knowledge"
	call := func(name string, args object, refused bool) object {
		t.Helper()
		req := object{"jsonrpc": "2.0", "method": "tools/call", "id": 1, "params": object{"name": name, "arguments": args}}
		raw, _ := d.service(token, "POST", path, req, 200)
		var reply struct {
			Result struct {
				IsError           bool
				Content           []struct{ Text string }
				StructuredContent object
			}
		}
		if json.Unmarshal(raw, &reply) != nil || len(reply.Result.Content) != 1 || reply.Result.IsError != refused || strings.Contains(string(raw), remote) || strings.Contains(string(raw), "private diagnostic") {
			t.Fatalf("%s unexpected result %.320s", name, raw)
		}
		text := reply.Result.Content[0].Text
		var data object
		if refused {
			if reply.Result.StructuredContent != nil || text == "" {
				t.Fatal("expected tool error")
			}
			return object{"error": text}
		}
		if json.Unmarshal([]byte(text), &data) != nil || !reflect.DeepEqual(data, reply.Result.StructuredContent) {
			t.Fatal("tool content mismatch")
		}
		return data
	}
	if msg := call("list_knowledge_bases", object{}, true)["error"]; msg != "This knowledge base is not available right now." || calls.Load() != 0 {
		t.Fatal("space available before cutover", msg)
	}
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_workspace_cutover_ledgers(id,tenant_id,phase,freeze_at,cutover_at,product_routes_enabled,capability_v2_enabled,integrated_mode_enabled,legacy_acl_read_only,source_revision_watermark,applied_revision_watermark)
 VALUES(gen_random_uuid(),$1,'observing',now(),now(),true,true,true,true,'{}','{}')`, d.Tenant)
	spaces := call("list_knowledge_bases", object{}, false)["knowledgeBases"].([]any)
	if len(spaces) != 1 || spaces[0].(object)["name"] != "项目文档" || spaces[0].(object)["id"] != control {
		t.Fatal(spaces)
	}
	args := object{"knowledgeBaseId": control, "query": "query"}
	result := call("search", args, false)["results"].([]any)[0].(object)
	if result["text"] != "证据<&>" || result["score"] != 0.908 || result["document"].(object)["url"] != d.URL+"/datasets/new/"+control+"/documents/doc" {
		t.Fatal(result)
	}
	args["mode"] = "research"
	if msg := call("search", args, true)["error"].(string); !strings.Contains(msg, "mode 'fast'") {
		t.Fatal(msg)
	}
	stop()
	d.start("api")
	path = "/openapi/v1/mcp/knowledge"
	doc := call("read_document", object{"knowledgeBaseId": control, "documentId": "doc"}, false)
	if doc["revision"] != float64(7) || doc["nextCursor"] != "c" || doc["passages"].([]any)[0].(object)["text"] != "passage" {
		t.Fatal(doc)
	}
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_external_access_policies(id,tenant_id,control_space_id,personal_agent_enabled) VALUES(gen_random_uuid(),$1,$2,false)`, d.Tenant, control)
	if msg := call("search", args, true)["error"].(string); !strings.Contains(msg, "not available to this connection") {
		t.Fatal(msg)
	}
	if visible := call("list_knowledge_bases", object{}, false); len(visible["knowledgeBases"].([]any)) != 0 || visible["note"] == nil {
		t.Fatal(visible)
	}
	d.JSON("DELETE", base+"/grants/"+issued["grant"].(object)["id"].(string), nil, 204)
	_, headers := d.service(token, "POST", path, object{"method": "ping", "id": 1}, 401)
	var issuedCount, uniqueTraces, reservations int
	err := db.QueryRow(t.Context(), `SELECT count(*),count(distinct trace_id),(SELECT count(*) FROM knowledge_fs_capability_issuance_reservations WHERE control_space_id=$1)
 FROM knowledge_fs_capability_issuance_audits WHERE control_space_id=$1 AND claims_summary->>'caller_kind'='interactive'`, control).Scan(&issuedCount, &uniqueTraces, &reservations)
	if err != nil || issuedCount != 5 || uniqueTraces != 5 || reservations != 4 {
		t.Fatal("knowledge authorization audit", issuedCount, uniqueTraces, reservations, err)
	}
	if !strings.Contains(headers.Get("WWW-Authenticate"), "invalid_token") || calls.Load() != 5 {
		t.Fatal("revocation or upstream call count", calls.Load())
	}
}

func TestKnowledgeFSDiscovery(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	const jwks = "/console/api/knowledge-fs/.well-known/jwks.json"
	const features = "knowledge-fs/features"
	const callback = "/inner/api/knowledge-fs/query-image"
	key := spaceKey(t)
	d.enableSpaces("http://127.0.0.1:1", key)
	d.env = append(d.env, "KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED=false", "INNER_API_KEY_FOR_PLUGIN=callback")
	stop := d.start("api")
	if d.json("", "GET", jwks, nil, 404)["code"] != "not_found" {
		t.Fatal("disabled keys")
	}
	d.service("", "GET", "/console/api/"+features, nil, 401)
	d.Login()
	check := func(upload, agent bool) {
		t.Helper()
		got := d.JSON("GET", features, nil, 200)
		if !reflect.DeepEqual(got, object{"upload_enabled": upload, "agent_enabled": agent}) {
			t.Fatal(got)
		}
	}
	check(false, false)
	stop()
	d.env = append(d.env, "KNOWLEDGE_FS_COMMUNITY_DEV_ENABLED=true", "AGENT_SHELL_ENABLED=false", "KNOWLEDGE_FS_JWKS_CACHE_MAX_AGE_SECONDS=72")
	stop = d.start("api")
	check(true, false)
	raw, headers := d.service("", "GET", jwks, nil, 200)
	var keys struct{ Keys []object }
	if json.Unmarshal(raw, &keys) != nil || len(keys.Keys) != 1 || len(keys.Keys[0]) != 6 || keys.Keys[0]["n"] != base64.RawURLEncoding.EncodeToString(key.N.Bytes()) || headers.Get("Cache-Control") != "public, max-age=72, must-revalidate" {
		t.Fatal("unexpected public key set")
	}
	d.service("", "GET", callback, nil, 404)
	auth := map[string]string{"X-Inner-Api-Key": "callback"}
	d.service("", "GET", callback, nil, 400, auth)
	const remote = "/inner/api/knowledge-fs/remote-image?url="
	d.service("", "GET", remote+d.URL, nil, 404)
	for uri, expected := range map[string]string{"": "knowledge_fs_object_storage_invalid_request", "file:///private": "remote_image_url_invalid", "https://account:secret@example.com/": "remote_image_url_invalid"} {
		if d.json("", "GET", remote+uri, nil, 400, auth)["code"] != expected {
			t.Fatal(uri)
		}
	}
	if d.json("", "GET", remote+d.URL+"/health", nil, 403, auth)["code"] != "remote_image_blocked" {
		t.Fatal("private remote image")
	}
	stop()
	d.env = append(d.env, "AGENT_SHELL_ENABLED=true")
	d.start("api")
	check(true, true)
}
