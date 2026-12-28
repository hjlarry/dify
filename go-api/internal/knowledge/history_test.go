package knowledge_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLegacyQueryHistory(t *testing.T) {
	t.Setenv("VECTOR_STORE", "milvus")
	c := setup(t)
	db := c.Storage.PG
	base := "datasets/" + c.JSON("POST", "datasets", object{"name": "Audit"}, 201)["id"].(string)
	dataset := strings.TrimPrefix(base, "datasets/")
	for _, suffix := range []string{"", "/milvus", "/pgvector"} {
		got := c.JSON("GET", "datasets/retrieval-setting"+suffix, nil, 200)["retrieval_method"].([]any)
		if suffix == "/milvus" && len(got) != 1 || suffix != "/milvus" && len(got) != 3 {
			t.Fatal(got)
		}
	}
	if c.JSON("GET", "datasets/api-base-info", nil, 200)["api_base_url"] != c.URL+"/v1" {
		t.Fatal("incorrect API URL")
	}
	ours, foreign := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by) VALUES($1,$2,'local','a','local.png',1,'png',$3),($4,uuid_generate_v4(),'local','b','private.png',4,'png',$3)", ours, c.Tenant, c.Account, foreign)
	raw, _ := json.Marshal([]object{{"content_type": "text_query", "content": "prompt"}, {"content_type": "image_query", "content": strings.ToUpper(ours)}, {"content_type": "image_query", "content": foreign}})
	pgtest.Exec(t, db, "INSERT INTO dataset_queries(dataset_id,content,source,created_by_role,created_by,created_at) VALUES($1,'plain','hit_testing','account',$2,'2020-01-01'),($1,$3,'hit_testing','account',$2,'2020-01-02')", dataset, c.Account, string(raw))
	got := c.JSON("GET", base+"/queries", nil, 200)
	rows := got["data"].([]any)
	if got["total"] != 2.0 || rows[1].(object)["queries"].([]any)[0].(object)["content"] != "plain" {
		t.Fatal(got)
	}
	items := rows[0].(object)["queries"].([]any)
	if len(items) != 3 || items[1].(object)["file_info"].(object)["id"] != ours || items[2].(object)["file_info"] != nil {
		t.Fatal(items)
	}
	if c.JSON("GET", base+"/use-check", nil, 200)["is_using"] != false {
		t.Fatal("unexpected use")
	}
	app := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Workflow','workflow',true,true)", app, c.Tenant)
	pgtest.Exec(t, db, "INSERT INTO app_dataset_joins(app_id,dataset_id) VALUES($1,$2)", app, dataset)
	if got := c.JSON("GET", base+"/related-apps", nil, 200); got["total"] != 1.0 || got["data"].([]any)[0].(object)["id"] != app {
		t.Fatal(got)
	}
	c.JSON("DELETE", base, nil, 409)
}
