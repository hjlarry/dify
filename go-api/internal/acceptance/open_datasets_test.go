package acceptance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenDatasets(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant
	path := base + "/datasets"
	body := object{"name": "Books", "indexing_technique": "economy", "permission": "all_team_members", "description": "Catalog"}
	d.json(read, "POST", path, body, 403)
	for _, bad := range []object{{}, {"name": ""}, {"name": "X", "provider": "external"}, {"name": "X", "unexpected": 1}, {"name": "X", "retrieval_model": object{"search_method": "keyword_search"}}, {"name": "X", "indexing_technique": "other"}} {
		d.json(token, "POST", path, bad, 422)
	}
	d.json(token, "POST", path, object{"name": "X", "permission": "partial_members"}, 400)
	first := d.json(token, "POST", path, body, 201)
	if len(first) != 13 || first["name"] != "Books" || first["permission"] != "all_team_members" || first["indexing_technique"] != "economy" || first["retrieval_model"] == nil || first["created_at"] == nil {
		t.Fatal(first)
	}
	item := path + "/" + first["id"].(string)
	d.json(token, "POST", path, body, 409)
	second := d.json(token, "POST", path, object{"name": "Book Returns"}, 201)
	d.json(read, "GET", path+"?keyword=bad", nil, 422)
	got := d.json(read, "GET", path+"?query=Book&limit=1", nil, 200)
	if got["total"] != float64(2) || got["has_more"] != true || len(got["data"].([]any)) != 1 || got["hints"].([]any)[0].(object)["input"].(object)["query"] != "Book" {
		t.Fatal(got)
	}
	bases := d.json(read, "GET", base+"/knowledge-bases?query=Books", nil, 200)
	row := bases["data"].([]any)[0].(object)
	fragment := row["node_data"].(object)
	if len(row) != 8 || row["usable"] != true || fragment["dataset_ids"].([]any)[0] != first["id"] || fragment["multiple_retrieval_config"].(object)["top_k"] != float64(4) {
		t.Fatal(bases)
	}
	d.json(token, "PATCH", item, object{"retrieval_model": object{"search_method": "keyword_search", "top_k": 3, "reranking_enable": false, "score_threshold_enabled": false, "weights": object{"vector_setting": object{"vector_weight": 1}}}}, 422)
	d.json(token, "PATCH", item, object{"name": nil}, 422)
	d.json(token, "PATCH", item, object{"indexing_technique": "high_quality"}, 422)
	d.json(token, "PATCH", item, object{"partial_member_list": []any{}}, 400)
	d.json(token, "PATCH", item, object{"permission": "partial_members"}, 400)
	v := d.json(token, "PATCH", item, object{"name": "Library", "description": "New", "retrieval_model": object{"search_method": "keyword_search", "reranking_enable": false, "top_k": 6, "score_threshold_enabled": false}}, 200)
	if len(v) != 14 || v["name"] != "Library" || v["description"] != "New" || v["retrieval_model"].(object)["top_k"] != float64(6) {
		t.Fatal(v)
	}
	if view := d.json(read, "GET", item, nil, 200); len(view) != 14 || view["name"] != "Library" {
		t.Fatal(view)
	}
	other := uuid.NewString()
	pgtest.Exec(t, pg, "INSERT INTO tenants(id,name) VALUES($1,'Other')", other)
	pgtest.Exec(t, pg, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", other, d.Account)
	d.json(token, "GET", openPrefix+"/workspaces/"+other+"/datasets/"+first["id"].(string), nil, 404)
	d.json(read, "DELETE", item, nil, 403)
	if d.json(token, "DELETE", item, nil, 200)["result"] != "success" {
		t.Fatal("delete")
	}
	d.json(read, "GET", item, nil, 404)
	d.json(token, "DELETE", path+"/"+second["id"].(string), nil, 200)
}

func TestOpenDatasetDocuments(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	datasets := openPrefix + "/workspaces/" + d.Tenant + "/datasets"
	ds := d.json(token, "POST", datasets, object{"name": "Manuals"}, 201)["id"].(string)
	base := datasets + "/" + ds
	path := base + "/documents"
	payload := object{"name": "Boats", "text": "Canal locks are closed.", "doc_language": "English", "process_rule": object{"mode": "automatic"}}
	d.json(token, "POST", path+":createByText", payload, 400)
	payload["indexing_technique"] = "economy"
	d.json(read, "POST", path+":createByText", payload, 403)
	d.json(token, "POST", path+":createByText", object{"name": "Empty", "text": ""}, 422)
	created := d.json(token, "POST", path+":createByText", payload, 200)
	doc := created["document"].(object)
	id := doc["id"].(string)
	batch := base + "/document-batches/" + created["batch"].(string)
	if len(created) != 2 || len(doc) != 14 || doc["name"] != "Boats" || doc["doc_language"] != "English" || doc["dataset_id"] != ds || doc["display_status"] != "queuing" || doc["document_process_rule"].(object)["dataset_id"] != ds || doc["updated_at"] == nil {
		t.Fatal(created)
	}
	var source, creator string
	if err := pg.QueryRow(t.Context(), "SELECT created_from,created_by::text FROM documents WHERE id=$1", id).Scan(&source, &creator); err != nil || source != "api" || creator != d.Account {
		t.Fatal("document owner", err)
	}
	url := path + "/" + id
	d.json(token, "POST", url+":updateByText", object{"text": "missing name"}, 422)
	d.json(token, "POST", url+":updateByText", object{}, 422)
	d.json(read, "GET", path+"?invalid=1", nil, 422)
	page := d.json(read, "GET", path+"?query=Boat", nil, 200)
	if page["total"] != float64(1) || page["data"].([]any)[0].(object)["id"] != id {
		t.Fatal(page)
	}
	if v := d.json(read, "GET", batch, nil, 200); v["display_status"] != "queuing" || len(v["documents"].([]any)[0].(object)) != 5 || v["error"] != nil {
		t.Fatal(v)
	}
	d.json(read, "GET", batch+"-unknown", nil, 404)
	d.start("worker")
	wait := func(name string) {
		t.Helper()
		d.await("OpenAPI document indexing", func() bool {
			v := d.json(read, "GET", batch, nil, 200)
			if v["display_status"] == "error" {
				t.Fatal(v)
			}
			return v["display_status"] == "available"
		})
		v := d.json(read, "GET", url, nil, 200)
		if v["completed_at"] == nil || v["display_status"] != "available" || v["name"] != name || v["document_process_rule"].(object)["mode"] != "automatic" {
			t.Fatal(v)
		}
	}
	wait("Boats")
	updated := d.json(token, "POST", url+":updateByText", object{"name": "Locks", "text": "Canal locks are open."}, 200)
	if len(updated) != 1 || updated["document"].(object)["id"] != id {
		t.Fatal(updated)
	}
	wait("Locks")
	d.json(read, "DELETE", url, nil, 403)
	if d.json(token, "DELETE", url, nil, 200)["result"] != "success" {
		t.Fatal("delete")
	}
	d.json(read, "GET", url, nil, 404)
}
