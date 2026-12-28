package knowledge_test

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"slices"
	"strings"
	"testing"
)

func (c *fixture) createText(key, ds, name, text string, extra object) string {
	c.T.Helper()
	body := object{"name": name, "text": text}
	for k, v := range extra {
		body[k] = v
	}
	return c.call(key, "POST", "/"+ds+"/document/create-by-text", body, 200)["document"].(object)["id"].(string)
}
func (c *fixture) economy(key, name string) string {
	c.T.Helper()
	return c.call(key, "POST", "", object{"name": name, "indexing_technique": "economy"}, 200)["id"].(string)
}

func TestDocumentTransitionsAndDurableCleanup(t *testing.T) {
	c := setup(t)
	db, key := c.Storage.PG, c.key()
	ds := c.economy(key, "lifecycle")
	a, b := c.createText(key, ds, "a", "keep", nil), c.createText(key, ds, "b", "test", nil)
	if a > b {
		a, b = b, a
	}
	root := "/" + ds + "/documents"
	path := root + "/" + a
	state := func(id string) string { return c.call(key, "GET", root+"/"+id, nil, 200)["display_status"].(string) }
	jobCount := func(kind string) int {
		t.Helper()
		var n int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM go_knowledge_jobs WHERE tenant_id=$1 AND dataset_id=$2 AND kind=$3", c.Tenant, ds, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if jobCount("ingest") != 2 {
		t.Fatal("missing ingest jobs")
	}
	c.JSON("PATCH", "datasets"+path+"/processing/pause", nil, 204)
	if state(a) != "paused" {
		t.Fatal(state(a))
	}
	c.JSON("PATCH", "datasets"+path+"/processing/resume", nil, 204)
	c.JSON("PATCH", "datasets"+path+"/processing/resume", nil, 400)
	if state(a) != "queuing" {
		t.Fatal(state(a))
	}
	c.JSON("PUT", "datasets"+path+"/metadata", object{"doc_type": "book", "doc_metadata": object{"title": "A", "isbn": 23, "extra": "x"}}, 200)
	var title, typ string
	if err := db.QueryRow(t.Context(), "SELECT doc_type,doc_metadata::text FROM documents WHERE id=$1", a).Scan(&typ, &title); err != nil || typ != "book" || title != `{"title": "A"}` {
		t.Fatal(err, typ, title)
	}
	pgtest.Exec(t, db, "UPDATE documents SET indexing_status='completed',completed_at=now() WHERE id=$1", a)
	c.JSON("PATCH", "datasets"+path+"/processing/pause", nil, 400)
	change := func(action string, want int, ids ...string) {
		t.Helper()
		c.call(key, "PATCH", root+"/status/"+action, object{"document_ids": ids}, want)
	}
	change("delete", 400, a)
	change("disable", 400, a, b)
	if state(a) != "available" || jobCount("refresh") != 0 {
		t.Fatal("partial batch committed")
	}
	c.JSON("PATCH", "datasets"+root+"/status/disable/batch?document_id="+a+"&document_id="+a, nil, 200)
	change("disable", 200, a)
	if jobCount("refresh") != 1 || state(a) != "disabled" {
		t.Fatal("duplicate disable")
	}
	change("archive", 200, a)
	change("enable", 200, a)
	if state(a) != "archived" || jobCount("refresh") != 1 {
		t.Fatal("archived document went live")
	}
	c.call(key, "DELETE", path, nil, 403)
	change("un_archive", 200, a, uuid.NewString())
	if state(a) != "available" || jobCount("refresh") != 2 {
		t.Fatal("unarchive")
	}
	pgtest.Exec(t, db, "UPDATE documents SET indexing_status='error',error='failed',enabled=false WHERE id=$1", b)
	c.JSON("POST", "datasets/"+ds+"/retry", object{"document_ids": []string{a, b, b}}, 204)
	if state(a) != "available" || state(b) != "queuing" || jobCount("ingest") != 4 {
		t.Fatal("retry")
	}
	n := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO document_segments(tenant_id,dataset_id,document_id,position,content,word_count,tokens,hit_count,status,completed_at,created_by,index_node_id)
 VALUES($1,$2,$3,1,'private-content',4,1,7,'completed',now(),$4,$5)`, c.Tenant, ds, a, c.Account, n)
	c.call(key, "DELETE", path, nil, 204)
	c.call(key, "GET", path, nil, 404)
	c.call(key, "DELETE", path, nil, 404)
	var nodes []string
	var details string
	var count int
	if err := db.QueryRow(t.Context(), `SELECT array(SELECT jsonb_array_elements_text(details->'nodes')),details::text,
  (SELECT count(*) FROM document_segments WHERE document_id=$1) FROM go_knowledge_jobs WHERE document_id=$1 AND kind='purge'`, a).Scan(&nodes, &details, &count); err != nil || !slices.Contains(nodes, n) || count != 0 || strings.Contains(details, "private-content") {
		t.Fatal(err, details, count)
	}
	c.call(key, "DELETE", "/"+ds, nil, 204)
	if jobCount("purge") != 2 {
		t.Fatal("deleting the dataset lost pending cleanup")
	}
}
