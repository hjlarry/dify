package usecase

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestKnowledgeBaseSummaries(t *testing.T) {
	g := domain.SpaceGrant{SpaceAccess: domain.SpaceAccess{Batch: []string{"a", "b"}}, Spaces: []string{"second", "first"}}
	visible := []string{"b", "a"}
	reply := knowledgeJSON(t, `{"items":[{"knowledgeSpaceId":"second","name":"A","description":"summary","private":true}]}`)
	got, err := knowledgeBases("https://console", 3, visible, g, reply)
	want := []domain.Object{{"id": "b", "name": "", "url": "https://console/datasets/new/b/documents"}, {"id": "a", "name": "A", "description": "summary", "url": "https://console/datasets/new/a/documents"}}
	if err != nil || got["note"] == nil || !reflect.DeepEqual(got["knowledgeBases"], want) {
		t.Fatal(got, err)
	}
	for _, text := range []string{`{"items":[{"knowledge_space_id":"unknown"}]}`, `{"items":[{"knowledgeSpaceId":"first"},{"knowledgeSpaceId":"first"}]}`} {
		if _, err := knowledgeBases("", 2, visible, g, knowledgeJSON(t, text)); err == nil {
			t.Fatal(text)
		}
	}
	got, err = knowledgeBases("", 0, nil, domain.SpaceGrant{}, nil)
	if err != nil || got["note"] != nil || !reflect.DeepEqual(got["knowledgeBases"], []domain.Object{}) {
		t.Fatal(got, err)
	}
}

// spec: knowledge-agent-access/outline-and-tidy-bounds
// spec: knowledge-agent-access/links-back-to-the-web-app
func TestKnowledgeTidy(t *testing.T) {
	summary := knowledgeJSON(t, `{"documents":{"pending":1,"scanning":2,"complete":3,"failed":4},"findings":[{"kind":"conflict","status":"open","count":2}]}`)
	page := knowledgeJSON(t, `{"items":[{"kind":"conflict","status":"open","id":"id","reason":"test","similarity":0.7126,"left":{"title":"A","revision":3,"documentId":"a","text":"a"},"right":{"title":"B","revision":4,"documentId":"b","text":"b"}}],"nextCursor":"more"}`)
	settings := knowledgeJSON(t, `{"enabled":true,"conflicts":true,"lastError":"scan_failed"}`)
	rows, _ := page.rows("items")
	rows[0].child("right")["text"] = strings.Repeat("x", 1501)
	got, err := knowledgeTidy("/base", summary, page, settings)
	if err != nil || got["nextCursor"] != "more" || got["truncated"] != true || got["reviewUrl"] != "/base/tidy" || got["note"] != "Tidy is still scanning (3 of 10 documents done); findings may be incomplete." {
		t.Fatal(got, err)
	}
	row := got["findings"].([]domain.Object)[0]
	if row["right"].(domain.Object)["text"] != strings.Repeat("x", 1500)+"…" {
		t.Fatal("Tidy quote length")
	}
	if row["similarity"] != 0.713 || row["right"].(domain.Object)["url"] != "/base/documents/b" || got["tidy"].(domain.Object)["lastError"] != "scan_failed" {
		t.Fatal(row)
	}
	settings["enabled"] = false
	got, err = knowledgeTidy("", summary, page, settings)
	if err != nil || got["tidy"].(domain.Object)["conflictDetection"] != false || !strings.Contains(got["note"].(string), "turned off") {
		t.Fatal(got, err)
	}
	progress := summary.child("documents")
	progress["scanning"] = json.Number("0")
	progress["pending"] = json.Number("0")
	settings["enabled"] = true
	settings["conflicts"] = false
	got, err = knowledgeTidy("", summary, page, settings)
	if err != nil || !strings.Contains(got["note"].(string), "Conflict detection is off") {
		t.Fatal(got, err)
	}
	settings["conflicts"] = true
	got, err = knowledgeTidy("", summary, page, settings)
	if err != nil || got["note"] != nil {
		t.Fatal(got, err)
	}
	settings["lastError"] = "private"
	if _, err := knowledgeTidy("", summary, page, settings); err == nil {
		t.Fatal("unrecognized last error")
	}
}
