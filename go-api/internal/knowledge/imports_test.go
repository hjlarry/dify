package knowledge_test

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func documentSource(ids ...string) object {
	return object{"type": "upload_file", "info_list": object{"data_source_type": "upload_file", "file_info_list": object{"file_ids": ids}}}
}
func customRule() object {
	return object{"mode": "custom", "rules": object{"pre_processing_rules": []object{{"id": "remove_extra_spaces", "enabled": false}, {"id": "remove_extra_spaces", "enabled": true}}, "segmentation": object{"delimiter": "!!", "max_tokens": 96, "chunk_overlap": 8}}}
}

func TestServiceDocumentImport(t *testing.T) {
	c := setup(t)
	key, db := c.key(), c.Storage.PG
	ds := c.call(key, "POST", "", object{"name": "Empty Dataset"}, 200)["id"].(string)
	base := "/" + ds
	add := base + "/document/create-by-text"
	c.call("", "POST", add, object{}, 401)
	c.call(key, "POST", add, object{"name": "一", "text": "text"}, 400)
	c.call(key, "POST", add, object{"name": "一", "text": "text", "indexing_technique": "economy", "process_rule": object{"mode": "custom"}}, 400)
	first := c.call(key, "POST", add, object{"name": "一", "text": "text", "indexing_technique": "economy", "process_rule": customRule()}, 200)
	doc := first["document"].(object)
	id, batch := doc["id"].(string), first["batch"].(string)
	path := base + "/documents/" + id
	if len(batch) != 20 || doc["created_from"] != "api" || doc["display_status"] != "queuing" || doc["position"] != 1.0 {
		t.Fatal(first)
	}
	file := doc["data_source_info"].(object)["upload_file_id"].(string)
	rule := c.JSON("GET", "datasets/process-rule?document_id="+id, nil, 200)["rules"].(object)
	if pre := rule["pre_processing_rules"].([]any); len(pre) != 1 || pre[0].(object)["enabled"] != true || rule["segmentation"].(object)["separator"] != "!!" {
		t.Fatal(rule)
	}
	if out := c.call(key, "POST", base+"/document/create_by_text", object{"name": "二", "text": "more"}, 200)["document"].(object); out["position"] != 2.0 || out["dataset_process_rule_id"] != doc["dataset_process_rule_id"] {
		t.Fatal(out)
	}
	c.call(key, "POST", add, object{"name": "三", "text": "another", "doc_form": "qa_model"}, 400)
	if out := c.call(key, "POST", path+"/update_by_text", object{"name": "renamed"}, 200); out["batch"] != "" || out["document"].(object)["name"] != "renamed" {
		t.Fatal(out)
	}
	uploadCount := func() int {
		var n int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM upload_files WHERE tenant_id=$1", c.Tenant).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	c.call(key, "POST", path+"/update-by-text", object{"text": "x"}, 400)
	c.call(key, "POST", path+"/update-by-text", object{"name": "changed", "text": "x"}, 400)
	if n := uploadCount(); n != 2 {
		t.Fatal("unattached upload persisted after failed update", n)
	}
	pgtest.Exec(t, db, "UPDATE documents SET indexing_status='completed',completed_at=now() WHERE id=$1", id)
	replace := c.call(key, "POST", path+"/update-by-text", object{"name": "changed", "text": "replacement"}, 200)
	doc = replace["document"].(object)
	if doc["id"] != id || doc["name"] != "changed" || doc["display_status"] != "queuing" || replace["batch"] != batch || doc["data_source_info"].(object)["upload_file_id"] == file {
		t.Fatal(replace)
	}
	var source string
	if err := db.QueryRow(t.Context(), "SELECT data_source_info FROM documents WHERE id=$1", id).Scan(&source); err != nil || !strings.Contains(source, file) {
		t.Fatal("lost pending cleanup", err, source)
	}
	media, b := form(t, "file.txt", "doc", map[string]string{"data": `{"process_rule":{"mode":"automatic","rules":"ignored"}}`})
	out := c.send(key, "POST", base+"/document/create_by_file", media, b, 200)
	fid := out["document"].(object)["id"].(string)
	pgtest.Exec(t, db, "UPDATE documents SET indexing_status='completed' WHERE id=$1", fid)
	media, b = form(t, "second.txt", "next", nil)
	updated := c.send(key, "PATCH", base+"/documents/"+fid, media, b, 200)["document"].(object)
	if updated["name"] != "second.txt" || updated["id"] != fid {
		t.Fatal(updated)
	}
	media, b = form(t, "second.txt", "again", nil)
	duplicate := c.send(key, "POST", base+"/document/create-by-file", media, b, 200)["document"].(object)
	if duplicate["id"] != fid {
		t.Fatal("failed to reuse named document", duplicate)
	}
}

func TestAtomicConsoleDocumentInit(t *testing.T) {
	c := setup(t)
	key := c.key()
	one, two := upload(t, c, "one.txt", "example"), upload(t, c, "two.txt", "example")
	body := object{"data_source": documentSource(one, uuid.NewString()), "indexing_technique": "economy"}
	c.JSON("POST", "datasets/init", body, 404)
	if got := c.call(key, "GET", "", nil, 200); got["total"] != 0.0 {
		t.Fatal(got)
	}
	file, err := c.svc.Files.Store.Upload(t.Context(), c.Tenant, one)
	if err != nil || file.Used {
		t.Fatal("first file marked used after rollback", err, file)
	}
	body["data_source"] = documentSource(two, one)
	result := c.JSON("POST", "datasets/init", body, 200)
	dataset, docs := result["dataset"].(object), result["documents"].([]any)
	if dataset["name"] != "two.txt..." || dataset["data_source_type"] != "upload_file" || len(docs) != 2 || docs[1].(object)["name"] != "one.txt" || docs[0].(object)["created_from"] != "web" {
		t.Fatal(result)
	}
	path := "datasets/" + dataset["id"].(string) + "/documents"
	c.JSON("POST", path, object{"data_source": documentSource(one), "duplicate": false}, 200)
	if got := c.JSON("GET", path, nil, 200); got["total"] != 3.0 {
		t.Fatal(got)
	}
}

type uploadPlan struct{ commercial.CommunityPorts }

func (uploadPlan) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	return commercial.TenantEntitlements{BillingEnabled: true, Plan: "team", Quotas: map[string]commercial.Quota{"documents_upload_quota": {Limit: 1}}}, nil
}

func TestConcurrentDocumentAdmission(t *testing.T) {
	c := setup(t)
	ctx, key := t.Context(), c.key()
	var actors []domain.Scope
	for _, name := range []string{"A", "B"} {
		ds := c.call(key, "POST", "", object{"name": name, "indexing_technique": "economy"}, 200)["id"].(string)
		actor, err := c.svc.Store.Authenticate(ctx, key, ds)
		if err != nil {
			t.Fatal(err)
		}
		actors = append(actors, actor)
	}
	c.svc.Auth.Config.BillingEnabled = true
	c.svc.Auth.SaaS = uploadPlan{}
	errs := make(chan error, 2)
	for _, actor := range actors {
		go func() {
			_, err := c.svc.Import(ctx, actor, domain.DocumentWrite{Input: &domain.FileInput{Name: "single", Data: []byte("first"), Text: true}})
			errs <- err
		}()
	}
	a, b := <-errs, <-errs
	if (a == nil) == (b == nil) {
		t.Fatal("expected exactly one admission", a, b)
	}
	var uploads, docs int
	if err := c.Storage.PG.QueryRow(ctx, "SELECT (SELECT count(*) FROM upload_files WHERE tenant_id=$1),(SELECT count(*) FROM documents WHERE tenant_id=$1)", c.Tenant).Scan(&uploads, &docs); err != nil || uploads != 1 || docs != 1 {
		t.Fatal(err, uploads, docs)
	}
}
