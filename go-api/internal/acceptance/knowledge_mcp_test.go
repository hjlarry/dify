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

// spec: knowledge-agent-access/revoked-personal-token
// spec: knowledge-agent-access/default-search
// spec: knowledge-agent-access/reading-a-long-document
// spec: knowledge-agent-access/document-still-processing
// spec: knowledge-agent-access/links-back-to-the-web-app
// spec: knowledge-agent-access/knowledge-service-outage
// spec: knowledge-agent-access/unknown-document
// spec: knowledge-agent-access/error-texts
func TestKnowledgeMCPJourney(t *testing.T) {
	key := spaceKey(t)
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	control, remote := uuid.NewString(), uuid.NewString()
	var calls atomic.Int32
	var traces sync.Map
	var documentState atomic.Value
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
			_, _ = fmt.Fprintf(w, `{"items":[{"knowledgeSpaceId":%q,"name":"项目文档","description":"目录","slug":"manual","revision":1}]}`, remote)
		case "/knowledge-spaces/" + remote + "/retrieval-tests":
			var req object
			if json.NewDecoder(r.Body).Decode(&req) != nil || req["query"] != "query" || req["includeText"] != true || claims["action"] != "queries.retrieval_test" {
				t.Error("retrieval request")
			}
			if req["mode"] == "research" {
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `{"error":"private diagnostic"}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"nodeId":"n","score":0.90812,"sources":["dense"],"projectionIds":[],"text":"证据<&>","citation":{"documentAssetId":"asset","documentVersion":7,"logicalDocumentId":"doc","artifactHash":"abc","sectionPath":["正文"]}}],"metrics":{"totalMs":5},"mode":"fast","traceId":"t"}`)
		case "/knowledge-spaces/" + remote + "/logical-documents/doc":
			if claims["action"] != "logical_documents.read" {
				t.Error("document request")
			}
			switch documentState.Load() {
			case "missing":
				w.WriteHeader(404)
				_, _ = io.WriteString(w, `{"error":"private diagnostic"}`)
				return
			case "pending":
				_, _ = fmt.Fprintf(w, `{"knowledgeSpaceId":%q,"id":"doc","status":"pending","title":"手册","createdAt":"2026-01-01T00:00:01Z","updatedAt":"2026-01-01T00:00:02Z","rowVersion":1,"userMetadata":{},"active":null}`, remote)
				return
			case "unavailable":
				w.WriteHeader(500)
				_, _ = io.WriteString(w, `{"error":"private diagnostic"}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"knowledgeSpaceId":%q,"id":"doc","status":"ready","title":"手册","createdAt":"2026-01-01T00:00:01Z","updatedAt":"2026-01-01T00:00:02Z","rowVersion":1,"userMetadata":{},"active":{"documentAssetId":"asset","documentId":"doc","knowledgeSpaceId":%q,"mimeType":"text/plain","revision":7,"sizeBytes":8}}`, remote, remote)
		case "/knowledge-spaces/" + remote + "/documents/doc/revisions/7/chunks":
			if claims["action"] != "documents.chunks.list" {
				t.Error("chunks request")
			}
			if r.URL.Query().Get("cursor") == "c" {
				_, _ = fmt.Fprintf(w, `{"items":[{"id":"p2","knowledgeSpaceId":%q,"documentId":"doc","documentRevision":7,"enabled":true,"text":"second"}]}`, remote)
				return
			}
			_, _ = fmt.Fprintf(w, `{"items":[{"id":"p","knowledgeSpaceId":%q,"documentId":"doc","documentRevision":7,"enabled":true,"text":"passage"}],"nextCursor":"c"}`, remote)
		default:
			t.Errorf("unexpected operation %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer kfs.Close()
	d.enableSpaces(kfs.URL, key)
	stop := d.start("api")
	d.Login()
	d.seedSpace(db, control, remote)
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
	d.cutoverSpaces(db)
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
	document := object{"knowledgeBaseId": control, "documentId": "doc"}
	page := call("read_document", object{"knowledgeBaseId": control, "documentId": "doc", "revision": doc["revision"], "cursor": doc["nextCursor"]}, false)
	if page["revision"] != doc["revision"] || page["nextCursor"] != nil || page["passages"].([]any)[0].(object)["text"] != "second" {
		t.Fatal(page)
	}
	documentState.Store("pending")
	for _, tool := range []string{"read_document", "get_document_outline"} {
		if msg := call(tool, document, true)["error"]; msg != "This document has no readable revision yet: it is still being processed. Try again later." {
			t.Fatal(tool, msg)
		}
	}
	documentState.Store("missing")
	if msg := call("get_document", document, true)["error"]; msg != "Not found." {
		t.Fatal(msg)
	}
	documentState.Store("unavailable")
	if msg := call("get_document", document, true)["error"]; msg != "The knowledge service is temporarily unavailable; retry shortly." {
		t.Fatal(msg)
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
	// A summary batch is audited but does not reserve a per-space operation.
	const expectedCalls = 10
	if err != nil || issuedCount != expectedCalls || uniqueTraces != expectedCalls || reservations != expectedCalls-1 {
		t.Fatal("knowledge authorization audit", issuedCount, uniqueTraces, reservations, err)
	}
	if !strings.Contains(headers.Get("WWW-Authenticate"), "invalid_token") || calls.Load() != expectedCalls {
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

// spec: knowledge-agent-access/narrow-a-connection
// spec: knowledge-agent-access/delete-a-personal-token
// spec: knowledge-agent-access/switch-the-workspace-off-and-on
// spec: knowledge-agent-access/sharing-is-withdrawn
// spec: knowledge-agent-access/personal-agents-turned-off-for-one-knowledge-base
// spec: knowledge-agent-access/a-knowledge-base-the-member-can-read-but-did-not-choose
// spec: knowledge-agent-access/member-leaves-the-workspace
// spec: knowledge-agent-access/same-answer-whatever-the-reason
// spec: knowledge-agent-access/a-change-applies-to-the-next-request
// spec: knowledge-agent-access/condition-restored
// spec: knowledge-agent-access/revoked-personal-token
func TestKnowledgeMCPAccessChanges(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	a, b, remote := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/knowledge-spaces/product-summaries/batch":
			var req struct {
				IDs []string `json:"knowledgeSpaceIds"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			var items []object
			for _, id := range req.IDs {
				items = append(items, object{"knowledgeSpaceId": id, "name": "Docs", "slug": "docs", "revision": 1})
			}
			_ = json.NewEncoder(w).Encode(object{"items": items})
		case "/knowledge-spaces/" + remote + "/logical-documents":
			reads.Add(1)
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	d.enableSpaces(server.URL, spaceKey(t))
	d.start("api")
	d.Login()
	d.cutoverSpaces(db)
	d.seedSpace(db, a, uuid.NewString())
	const base = "knowledge-fs/agent-access"
	const path = "/openapi/v1/mcp/knowledge"
	issue := func() object {
		return d.JSON("POST", base+"/tokens", object{"name": "Local", "knowledge_base_ids": []string{a}}, 201)
	}
	tokenInfo := issue()
	token := tokenInfo["token"].(string)
	grant := base + "/grants/" + tokenInfo["grant"].(object)["id"].(string)
	request := func(name string, args object) object {
		return object{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": object{"name": name, "arguments": args}}
	}
	documents := request("list_documents", object{"knowledgeBaseId": b})
	check := func(visible, chosen bool) {
		t.Helper()
		before := reads.Load()
		got := d.json(token, "POST", path, documents, 200)["result"].(object)
		if visible {
			if got["isError"] == true || !reflect.DeepEqual(got["structuredContent"].(object)["documents"], []any{}) || reads.Load() != before+1 {
				t.Fatal(got)
			}
		} else {
			text := "Knowledge base " + b + " is not available to this connection. Call list_knowledge_bases to see the ones you can use."
			if got["isError"] != true || got["structuredContent"] != nil || got["content"].([]any)[0].(object)["text"] != text || reads.Load() != before {
				t.Fatal(got)
			}
		}
		list := d.json(token, "POST", path, request("list_knowledge_bases", object{}), 200)["result"].(object)["structuredContent"].(object)
		rows := list["knowledgeBases"].([]any)
		ids := map[string]bool{}
		for _, row := range rows {
			ids[row.(object)["id"].(string)] = true
		}
		want := map[string]bool{a: true}
		if visible {
			want[b] = true
		}
		if len(rows) != len(want) || !reflect.DeepEqual(ids, want) {
			t.Fatal(list)
		}
		if chosen && !visible {
			if note, _ := list["note"].(string); !strings.HasPrefix(note, "1 knowledge base(s)") {
				t.Fatal(list)
			}
		} else if list["note"] != nil {
			t.Fatal(list)
		}
	}
	check(false, false) // Does not exist.
	d.seedSpace(db, b, remote)
	check(false, false) // Readable by the member but never chosen.
	d.JSON("PATCH", grant, object{"knowledge_base_ids": []string{a, b}}, 200)
	check(true, true)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET visibility='only_me', owner_account_id=gen_random_uuid() WHERE id=$1`, b)
	check(false, true)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=$2 WHERE id=$1`, b, d.Account)
	check(true, true)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_external_access_policies(tenant_id,control_space_id,personal_agent_enabled) VALUES($1,$2,false)`, d.Tenant, b)
	check(false, true)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_external_access_policies SET personal_agent_enabled=true WHERE control_space_id=$1`, b)
	check(true, true)
	d.JSON("PATCH", grant, object{"knowledge_base_ids": []string{a}}, 200)
	check(false, false)
	d.JSON("PATCH", grant, object{"knowledge_base_ids": []string{a, b}}, 200)
	d.JSON("PATCH", base+"/workspace", object{"enabled": false}, 200)
	if got := d.json(token, "POST", path, documents, 403); got["error"] != "agent_access_disabled" {
		t.Fatal(got)
	}
	d.JSON("PATCH", base+"/workspace", object{"enabled": true}, 200)
	check(true, true)

	rejected := func(value string) {
		t.Helper()
		before := reads.Load()
		raw, h := d.service(value, "POST", path, documents, 401)
		if !strings.Contains(h.Get("WWW-Authenticate"), `error="invalid_token"`) || strings.Contains(string(raw), "documents") || reads.Load() != before {
			t.Fatal("invalid token exposed knowledge data")
		}
	}
	d.JSON("DELETE", grant, nil, 204)
	rejected(token)
	first, second := issue()["token"].(string), issue()["token"].(string)
	list := request("list_knowledge_bases", object{})
	d.service(first, "POST", path, list, 200)
	d.service(second, "POST", path, list, 200)
	pgtest.Exec(t, db, `UPDATE accounts SET status='banned' WHERE id=$1`, d.Account)
	rejected(first)
	rejected(second)
	pgtest.Exec(t, db, `UPDATE accounts SET status='active' WHERE id=$1`, d.Account)
	d.service(first, "POST", path, list, 200)
	d.service(second, "POST", path, list, 200)
	pgtest.Exec(t, db, `DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2`, d.Tenant, d.Account)
	rejected(first)
	rejected(second)
}
