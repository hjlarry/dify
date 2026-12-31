package usecase

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// spec: knowledge-agent-access/links-back-to-the-web-app
func TestKnowledgeDocumentProjection(t *testing.T) {
	reply := knowledgeJSON(t, `{"data":[{"id":"doc","knowledgeSpaceId":"s","title":"原文","status":"ready","createdAt":"2026-02-01T09:00:01Z","updated_at":"2026-02-02T08:00:09.052+08:00","rowVersion":3,"userMetadata":{"title":"user","document_id":"unchanged","big":9223372036854775809},"active":{"knowledge_space_id":"s","documentId":"doc","documentAssetId":"asset","revision":2,"mimeType":"text/plain","sizeBytes":0}}],"next_cursor":"c"}`)
	got, err := knowledgeDocuments(reply, "s", "/base")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Object{"id": "doc", "title": "原文", "status": "ready", "enabled": true, "updatedAt": "2026-02-02 08:00:09.052000+08:00", "url": "/base/documents/doc", "revision": 2, "mimeType": "text/plain", "sizeBytes": 0}
	if !reflect.DeepEqual(got, domain.Object{"documents": []domain.Object{want}, "nextCursor": "c"}) {
		t.Fatal(got)
	}
	rows, _ := reply.data()
	row := rows[0]
	detail, err := knowledgeDocument(row, "s", "/base", "doc")
	want["createdAt"] = "2026-02-01 09:00:01+00:00"
	want["metadata"] = domain.Object{"title": "user", "document_id": "unchanged", "big": json.Number("9223372036854775809")}
	if err != nil || !reflect.DeepEqual(detail, want) {
		t.Fatal(detail, err)
	}
	if _, err := knowledgeDocument(row, "s", "/base", "other"); err == nil {
		t.Fatal("cross-document response")
	}
	if _, err := knowledgeDocuments(reply, "other", "/base"); err == nil {
		t.Fatal("cross-space response")
	}
	row.child("active")["document_id"] = "other"
	if _, err := knowledgeDocument(row, "s", "/base", "doc"); err == nil {
		t.Fatal("cross-document active revision")
	}
	row["active"] = nil
	row["status"] = "pending"
	row["enabled"] = false
	got, err = knowledgeDocument(row, "s", "/base", "doc")
	if err != nil || got["revision"] != nil || got["enabled"] != false {
		t.Fatal(got, err)
	}
	if _, err := knowledgeDocuments(knowledgeRow{"items": []any{}}, "s", ""); err != nil {
		t.Fatal(err)
	}
}

// spec: knowledge-agent-access/outline-and-tidy-bounds
func TestKnowledgeOutlineProjection(t *testing.T) {
	reply := knowledgeJSON(t, `{"knowledgeSpaceId":"s","document_asset_id":"asset","nodes":[{"level":1,"title":"A","startPage":1,"end_page":4,"children":[{"level":2,"title":"子","summary":"简介"}]},{"level":1,"title":"B"}]}`)
	got, err := knowledgeOutline(reply, "s", "asset", "doc")
	if err != nil || !reflect.DeepEqual(got, domain.Object{"documentId": "doc", "sections": []domain.Object{{"title": "A", "level": 1, "startPage": 1, "endPage": 4}, {"title": "子", "level": 2, "summary": "简介"}, {"title": "B", "level": 1}}}) {
		t.Fatal(got, err)
	}
	if _, err := knowledgeOutline(reply, "s", "other", "doc"); err == nil {
		t.Fatal("wrong asset")
	}
	nodes := make([]any, 401)
	for i := range nodes {
		nodes[i] = domain.Object{"level": json.Number("1"), "title": "one"}
	}
	nodes[0].(domain.Object)["summary"] = strings.Repeat("摘", 601)
	reply["nodes"] = nodes[:1]
	got, err = knowledgeOutline(reply, "s", "asset", "doc")
	if err != nil || got["truncated"] != true || got["sections"].([]domain.Object)[0]["summary"] != strings.Repeat("摘", 600)+"…" {
		t.Fatal("oversized summary", err)
	}
	delete(nodes[0].(domain.Object), "summary")
	for n := 399; n <= 401; n++ {
		reply["nodes"] = nodes[:n]
		got, err = knowledgeOutline(reply, "s", "asset", "doc")
		if err != nil || len(got["sections"].([]domain.Object)) != min(400, n) || (got["truncated"] == true) != (n >= 400) {
			t.Fatal(n, err)
		}
	}
}

// spec: knowledge-agent-access/reading-bounds
// spec: knowledge-agent-access/links-back-to-the-web-app
func TestKnowledgePassageProjection(t *testing.T) {
	const doc = `"knowledgeSpaceId":"s","document_id":"d","documentRevision":3,`
	reply := knowledgeJSON(t, `{"items":[{`+doc+`"enabled":true,"id":"x","sectionPath":["1"],"text":""},{`+doc+`"enabled":true,"parentChunkId":"x","text":"child"},{`+doc+`"enabled":false,"text":"hidden"}],"nextCursor":"c"}`)
	rows, _ := reply.data()
	rows[0]["text"] = strings.Repeat("中", 6001)
	got, err := knowledgePassages(reply, "s", "/base", "d", 3)
	if err != nil || got["truncated"] != true || got["nextCursor"] != "c" || got["url"] != "/base/documents/d" {
		t.Fatal(err)
	}
	p := got["passages"].([]domain.Object)
	if len(p) != 1 || p[0]["text"] != strings.Repeat("中", 6000)+"…" {
		t.Fatal("disabled, child or oversized passage")
	}
	if _, err := knowledgePassages(reply, "s", "/base", "d", 2); err == nil {
		t.Fatal("wrong revision")
	}
}
