package usecase

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func knowledgeJSON(t *testing.T, text string) knowledgeRow {
	t.Helper()
	var row knowledgeRow
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if err := d.Decode(&row); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestKnowledgeSearchProjection(t *testing.T) {
	reply := knowledgeJSON(t, `{"mode":"fast","items":[{"node_id":"n","score":-1.23456,"text":"你好","citation":{"document_title":"报告","document_version":11,"logical_document_id":"a","logical_document_revision":2,"page_number":0,"section_path":["head"],"internal":"private"}},{"node_id":"n2","score":2,"citation":{"document_version":5}}]}`)
	out, err := knowledgeSearch(reply, "https://console/datasets/new/x", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.Object{"mode": "fast", "results": []domain.Object{{"nodeId": "n", "score": -1.235, "text": "你好", "page": 0, "sectionPath": []string{"head"}, "document": domain.Object{"id": "a", "url": "https://console/datasets/new/x/documents/a", "revision": 2, "title": "报告"}}}, "truncated": true}
	if !reflect.DeepEqual(out, want) {
		t.Fatal(out)
	}
	all, err := knowledgeSearch(reply, "", 0)
	if err != nil || all["truncated"] != nil {
		t.Fatal(all, err)
	}
	second := all["results"].([]domain.Object)[1]
	if second["text"] != "" || second["page"] != nil || !reflect.DeepEqual(second["document"], domain.Object{"revision": 5, "title": nil}) {
		t.Fatal(second)
	}
	for _, v := range []string{`{}`, `{"items":[{}]}`, `{"items":[{"citation":{"document_version":1},"score":{}}]}`} {
		if _, err := knowledgeSearch(knowledgeJSON(t, v), "", 0); err == nil {
			t.Fatal(v)
		}
	}
}
func TestKnowledgeTextBudgets(t *testing.T) {
	var b knowledgeBudget
	text := strings.Repeat("字🤗", 1500)
	for i := 0; i < 8; i++ {
		v := b.take(text, 3000)
		if len(v) != len(text) || b.truncated {
			t.Fatal(i)
		}
	}
	if b.take("x", 3000) != "…" || !b.truncated || b.take("", 10) != "" || b.used != 24000 {
		t.Fatal(b)
	}
	var short knowledgeBudget
	if short.take("📖中文", 2) != "📖中…" || short.used != 2 || !short.truncated {
		t.Fatal(short)
	}
	for _, tool := range []string{"read_path", "read_chunk"} {
		full := strings.Repeat("图🙂", 10000)
		args := domain.Object{"path": "p", "nodeId": "n"}
		for _, suffix := range []string{"", "!"} {
			raw := full + suffix
			reply := knowledgeRow{"path": "p", "text": raw, "contentType": "text/plain", "truncated": false, "node": domain.Object{"text": raw}, "citation": domain.Object{"pageNumber": json.Number("0")}}
			got, err := knowledgeFiles(tool, args, reply)
			if err != nil || got["text"] != full || (got["truncated"] == true) != (suffix != "") || tool == "read_chunk" && got["page"] != 0 {
				t.Fatalf("%s suffix=%q err=%v", tool, suffix, err)
			}
		}
	}
}
func TestKnowledgeFileProjections(t *testing.T) {
	reply := knowledgeJSON(t, `{"items":[{"metadata":{"private":"test"},"kind":"resource","resource_type":"document","name":"r","path":"p"}],"path":"p","nextCursor":"c","truncated":true}`)
	out, err := knowledgeFiles("browse", nil, reply)
	want := domain.Object{"entries": []domain.Object{{"kind": "resource", "resourceType": "document", "name": "r", "path": "p"}}, "path": "/knowledge", "nextCursor": "c", "truncated": true}
	if err != nil || !reflect.DeepEqual(out, want) {
		t.Fatal(err, out)
	}
	grep := knowledgeJSON(t, `{"matches":[{"kind":"node","path":"p","nodeId":"n","metadata":{},"startOffset":0,"end_offset":2,"snippet":"xx"}],"path":"p","next_cursor":"c","truncated":false}`)
	page, err := knowledgeFiles("grep", nil, grep)
	if err != nil || page["note"] == nil || page["nextCursor"] != "c" || page["truncated"] != nil {
		t.Fatal(page, err)
	}
	page, err = knowledgeFiles("grep", domain.Object{"limit": 1}, grep)
	if err != nil || page["note"] != nil {
		t.Fatal(page, err)
	}
	for _, tool := range []string{"grep", "browse", "read_path"} {
		if _, err := knowledgeFiles(tool, nil, knowledgeRow{"path": "x", "truncated": false}); err == nil {
			t.Fatal(tool)
		}
	}
}
