package knowledge_test

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"testing"
)

func TestDocumentMetadataAtomicity(t *testing.T) {
	c := setup(t)
	db := c.Storage.PG
	key := c.key()
	id := c.call(key, "POST", "", object{"name": "Fields"}, 200)["id"].(string)
	doc := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO documents(id,tenant_id,dataset_id,position,data_source_type,batch,name,created_from,created_by,created_at) VALUES($1,$2,$3,1,'upload_file','01','成本','api',$4,'2025-01-01 00:00:00.123')", doc, c.Tenant, id, c.Account)
	base := "/" + id + "/metadata"
	c.call(key, "POST", base, object{"type": "string", "name": "uploader"}, 400)
	title := c.call(key, "POST", base, object{"type": "string", "name": "title"}, 201)["id"].(string)
	field := c.JSON("POST", "datasets"+base, object{"type": "number", "name": "budget"}, 201)["id"].(string)
	c.call(key, "POST", base, object{"type": "number", "name": "budget"}, 400)
	c.JSON("POST", "datasets"+base+"/built-in/enable", object{}, 204)
	check := func() object {
		t.Helper()
		var out object
		if err := db.QueryRow(t.Context(), "SELECT doc_metadata FROM documents WHERE tenant_id=$1 AND id=$2", c.Tenant, doc).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := check(); got["document_name"] != "成本" || got["source"] != "file_upload" || got["upload_date"] != 1735689600.123 || got["uploader"] != "Owner" {
		t.Fatal(got)
	}
	send := func(want int, ops ...object) {
		t.Helper()
		c.call(key, "POST", "/"+id+"/documents/metadata", object{"operation_data": ops}, want)
	}
	op := func(document, id string, v any, partial bool) object {
		return object{"document_id": document, "partial_update": partial, "metadata_list": []object{{"id": id, "name": "stale", "value": v}}}
	}
	send(200, op(doc, title, "文档", false), op(doc, field, 25.25, true))
	send(400, op(doc, title, "rollback", false), op(doc, field, true, true))
	send(404, op(doc, field, 50, true), op(uuid.NewString(), title, "error", false))
	send(404, op(doc, uuid.NewString(), nil, false))
	if got := check(); got["title"] != "文档" || got["budget"] != 25.25 || got["stale"] != nil || len(got) != 7 {
		t.Fatal(got)
	}
	c.call(key, "PATCH", base+"/"+field, object{"name": "amount"}, 200)
	if got := check(); got["budget"] != nil || got["amount"] != 25.25 {
		t.Fatal(got)
	}
	for _, f := range c.call(key, "GET", base, nil, 200)["doc_metadata"].([]any) {
		if f.(object)["count"] != 1.0 {
			t.Fatal(f)
		}
	}
	send(200, op(doc, field, nil, false))
	if got := check(); len(got) != 6 || got["title"] != nil {
		t.Fatal(got)
	} else if v, ok := got["amount"]; !ok || v != nil {
		t.Fatal(got)
	}
	c.call(key, "DELETE", base+"/"+field, nil, 204)
	c.call(key, "POST", base+"/built-in/disable", nil, 200)
	if got := check(); len(got) != 0 {
		t.Fatal(got)
	}
	if got := c.call(key, "GET", base, nil, 200)["doc_metadata"].([]any); len(got) != 1 || got[0].(object)["count"] != 0.0 {
		t.Fatal(got)
	}
}
