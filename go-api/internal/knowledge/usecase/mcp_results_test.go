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

// spec: knowledge-agent-access/default-search
// spec: knowledge-agent-access/more-matches-than-requested
// spec: knowledge-agent-access/links-back-to-the-web-app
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

// spec: knowledge-agent-access/search-and-grep-bounds
// spec: knowledge-agent-access/reading-bounds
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

// spec: knowledge-agent-access/default-search
// spec: knowledge-agent-access/long-passages
// spec: knowledge-agent-access/more-matches-than-requested
// spec: knowledge-agent-access/search-and-grep-bounds
// spec: knowledge-agent-access/reading-bounds
func TestKnowledgeProjectionLimits(t *testing.T) {
	// Use multibyte text and include another result after exhausting the
	// shared budget. The ellipsis is a marker, as in the 1.21.1 response.
	repeat := func(row domain.Object, n int) []any {
		items := make([]any, n)
		for i := range items {
			items[i] = row
		}
		return items
	}
	check := func(out domain.Object, err error, list, key string, count, limit int) {
		t.Helper()
		if err != nil || out["truncated"] != true {
			t.Fatal(list, "should be truncated", err)
		}
		items := out[list].([]domain.Object)
		if len(items) != count {
			t.Fatal(list, len(items))
		}
		left := 24000
		for i, item := range items {
			n := min(limit, left)
			if item[key] != strings.Repeat("字", n)+"…" {
				t.Fatal(list, i, "wrong truncation")
			}
			left -= n
		}
	}
	item := domain.Object{"nodeId": "n", "score": json.Number("0.5"), "text": strings.Repeat("字", 3001), "citation": domain.Object{"documentVersion": json.Number("1")}}
	out, err := knowledgeSearch(knowledgeRow{"mode": "fast", "items": repeat(item, 11)}, "/base", 0)
	check(out, err, "results", "text", 10, 3000)
	match := domain.Object{"path": "/knowledge/d", "kind": "node", "metadata": domain.Object{}, "snippet": strings.Repeat("字", 1001), "startOffset": json.Number("0"), "endOffset": json.Number("1001")}
	out, err = knowledgeFiles("grep", domain.Object{"limit": 25}, knowledgeRow{"path": "/knowledge", "matches": repeat(match, 25), "truncated": false})
	check(out, err, "matches", "snippet", 25, 1000)
	chunk := domain.Object{"id": "c", "documentId": "d", "knowledgeSpaceId": "s", "documentRevision": json.Number("2"), "text": strings.Repeat("字", 6001), "enabled": true}
	out, err = knowledgePassages(knowledgeRow{"items": repeat(chunk, 5)}, "s", "/base", "d", 2)
	check(out, err, "passages", "text", 5, 6000)
}
