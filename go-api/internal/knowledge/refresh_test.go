package knowledge_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (c *fixture) ingest() domain.Job {
	c.T.Helper()
	j := c.claim("ingest")
	if err := c.svc.Ingest(c.T.Context(), j); err != nil {
		c.T.Fatal(err)
	}
	return j
}
func (c *fixture) refresh() domain.Job {
	c.T.Helper()
	j := c.claim("refresh")
	if err := c.svc.Refresh(c.T.Context(), j); err != nil {
		c.T.Fatal(err)
	}
	return j
}
func (c *fixture) recalled(key, ds, text string) []any {
	c.T.Helper()
	got := c.call(key, "POST", "/"+ds+"/retrieve", object{"query": text}, 200)
	return got["records"].([]any)
}
func (c *fixture) expectText(key, ds, query, content string) string {
	c.T.Helper()
	rows := c.recalled(key, ds, query)
	if len(rows) == 0 && content == "" {
		return ""
	}
	if len(rows) != 1 {
		c.T.Fatalf("%s got %d records, want %q", query, len(rows), content)
	}
	row := rows[0].(object)["segment"].(object)
	if row["content"] != content || row["enabled"] != true || row["status"] != "completed" {
		c.T.Fatalf("query %q got %#v", query, row)
	}
	return domain.Text(row["id"])
}
func TestIngestAndReindex(t *testing.T) {
	for _, storage := range []string{"database", "file"} {
		t.Run(storage, func(t *testing.T) {
			t.Setenv("KEYWORD_DATA_SOURCE_TYPE", storage)
			c := setup(t)
			ctx, key := t.Context(), c.key()
			ds := c.economy(key, "go")
			doc := c.createText(key, ds, "sample", "Dify    workflow!!PostgreSQL 数据库", object{"process_rule": customRule()})
			path := "/" + ds + "/documents/" + doc
			j := c.ingest()
			c.expectText(key, ds, "workflow", "")
			done := c.refresh()
			d := c.readSource(j)
			if d.Status != "completed" || !d.Completed || done.ID != j.ID {
				t.Fatal(d.Status)
			}
			id := c.expectText(key, ds, "workflow", "Dify workflow")
			c.expectText(key, ds, "数据库", "PostgreSQL 数据库")
			segment := path + "/segments/" + id
			c.call(key, "POST", segment, object{"segment": object{"content": "Python document"}}, 200)
			c.refresh()
			c.expectText(key, ds, "workflow", "")
			c.expectText(key, ds, "Python", "Python document")
			c.call(key, "POST", segment, object{"segment": object{"keywords": []string{"manual"}}}, 200)
			c.refresh()
			c.expectText(key, ds, "manual", "Python document")
			c.expectText(key, ds, "Python", "")
			for _, action := range []string{"disable", "enable"} {
				c.call(key, "PATCH", "/"+ds+"/documents/status/"+action, object{"document_ids": []string{doc}}, 200)
				c.refresh()
				want := ""
				if action == "enable" {
					want = "Python document"
				}
				c.expectText(key, ds, "manual", want)
			}
			c.call(key, "POST", path+"/update-by-text", object{"name": "revision", "text": "replacement content"}, 200)
			c.ingest()
			c.refresh()
			c.expectText(key, ds, "replacement", "replacement content")
			c.expectText(key, ds, "manual", "")
			c.expectText(key, ds, "数据库", "")
			k := domain.Index{Tenant: c.Tenant, Dataset: ds}
			typ, data, err := c.svc.Store.KeywordIndex(ctx, k)
			if typ != storage || err != nil {
				t.Fatal(typ, err)
			}
			if typ != "database" {
				data, err = c.svc.Files.Objects.Read(ctx, keyword.ObjectKey(c.Tenant, ds), 4096)
			}
			table, e := keyword.Decode(data)
			if err != nil || e != nil || len(table["replacement"]) != 1 || len(table["manual"]) != 0 || len(table["workflow"]) != 0 {
				t.Fatal(err, e, table)
			}
		})
	}
}

func TestConcurrentKeywordReplacement(t *testing.T) {
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.economy(key, "parallel")
	for i := range 6 {
		c.createText(key, ds, string(rune('a'+i)), "shared term", nil)
		c.ingest()
	}
	var group sync.WaitGroup
	for range 6 {
		j := c.claim("refresh")
		group.Go(func() {
			if err := c.svc.Refresh(ctx, j); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	_, data, err := c.svc.Store.KeywordIndex(ctx, domain.Index{Tenant: c.Tenant, Dataset: ds})
	table, e := keyword.Decode(data)
	if err != nil || e != nil || len(table["shared"]) != 6 {
		t.Fatal(err, e, table)
	}
}

func TestRejectObsoleteIndex(t *testing.T) {
	c := setup(t)
	ctx, key := t.Context(), c.key()
	ds := c.economy(key, "stale")
	doc := c.createText(key, ds, "doc", "original", nil)
	c.ingest()
	j := c.claim("refresh")
	w, err := c.svc.Store.IndexWork(ctx, j)
	if err != nil || !w.Initial {
		t.Fatal(err)
	}
	actor := c.indexActor(j)
	pgtest.Exec(t, c.Storage.PG, "UPDATE document_segments SET content='current' WHERE document_id=$1", doc)
	change := domain.IndexUpdate{Terms: map[string][]string{w.Segments[0].Node: {"original"}}}
	if err = c.svc.Store.CommitIndex(ctx, j, actor, w, change); !errors.Is(err, domain.ErrIndexChanged) {
		t.Fatal(err)
	}
	if c.readSource(j).Completed {
		t.Fatal("premature completion")
	}
	if err = c.svc.Refresh(ctx, j); err != nil {
		t.Fatal(err)
	}
	if err = c.svc.Refresh(ctx, j); !errors.Is(err, domain.ErrLease) {
		t.Fatal(err)
	}
	c.expectText(key, ds, "current", "current")
	c.expectText(key, ds, "original", "")
}

func TestIndexCompletionPreservesSegmentEditTime(t *testing.T) {
	c := setup(t)
	key := c.key()
	ds := c.economy(key, "edit times")
	doc := c.createText(key, ds, "guide", "penguin colony", nil)
	c.ingest()
	// Simulate an upload whose embeddings finish in a later second. Web
	// uses updated_at > created_at to decide whether to show "Edited".
	pgtest.Exec(t, c.Storage.PG, `UPDATE document_segments SET created_at=now()-interval '1 hour',updated_at=now()-interval '1 hour' WHERE document_id=$1`, doc)
	c.refresh()
	path := "/" + ds + "/documents/" + doc + "/segments"
	read := func() object {
		return c.call(key, "GET", path, nil, 200)["data"].([]any)[0].(object)
	}
	initial := read()
	if initial["created_at"] != initial["updated_at"] || initial["updated_by"] != nil || initial["status"] != "completed" {
		t.Fatal("index completion marked a new segment as edited")
	}
	c.call(key, "POST", path+"/"+initial["id"].(string), object{"segment": object{"content": "walrus expedition"}}, 200)
	c.refresh()
	edited := read()
	if edited["updated_by"] != c.Account || edited["created_at"] != initial["created_at"] || edited["updated_at"].(float64) <= edited["created_at"].(float64) {
		t.Fatal("an actual edit must advance the segment edit time")
	}
}
