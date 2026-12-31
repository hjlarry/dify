package knowledge_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLegacyDocumentReadProjections(t *testing.T) {
	c := setup(t)
	db, key := c.Storage.PG, c.key()
	ds := c.call(key, "POST", "", object{"name": "知识库"}, 200)["id"].(string)
	other := c.call(key, "POST", "", object{"name": "其他库"}, 200)["id"].(string)
	file := upload(t, c, "旧文件.txt", "示例")
	rid, did, second := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO dataset_process_rules(id,dataset_id,mode,rules,created_by) VALUES($1,$2,'custom','{"segmentation":{"delimiter":"!","max_tokens":333}}',$3)`, rid, ds, c.Account)
	pgtest.Exec(t, db, `INSERT INTO documents(id,tenant_id,dataset_id,position,data_source_type,data_source_info,batch,name,created_from,created_by,indexing_status,dataset_process_rule_id,is_paused,word_count)
 VALUES($1,$2,$3,1,'upload_file',$4,'batch','first','web',$5,'completed',$6,false,42),
 ($7,$2,$3,2,'upload_file',$4,'batch','second','web',$5,'waiting',$6,true,0)`, did, c.Tenant, ds, `{"upload_file_id":"`+file+`","_pending_upload_cleanup_ids":["hidden"]}`, c.Account, rid, second)
	pgtest.Exec(t, db, `INSERT INTO document_segments(tenant_id,dataset_id,document_id,position,content,word_count,tokens,hit_count,status,completed_at,created_by)
 VALUES($1,$2,$3,1,'text',4,1,7,'completed',now(),$4),($1,$2,$3,2,'old',3,1,0,'re_segment',now(),$4)`, c.Tenant, ds, did, c.Account)
	root := "/" + ds + "/documents"
	list := c.JSON("GET", "datasets"+root+"?limit=1&sort=-hit_count&fetch=yes", nil, 200)
	row := list["data"].([]any)[0].(object)
	if list["total"] != 2.0 || list["has_more"] != true || row["id"] != did || row["total_segments"] != 1.0 || row["completed_segments"] != 1.0 || row["hit_count"] != 7.0 {
		t.Fatal(list)
	}
	if row["process_rule_dict"].(object)["rules"].(object)["segmentation"].(object)["separator"] != "!" {
		t.Fatal(row)
	}
	b, _ := json.Marshal(list)
	if bytes.Contains(b, []byte("hidden")) {
		t.Fatal("disclosed pending cleanup IDs")
	}
	if res := c.call(key, "GET", root+"?page=9&status=paused", nil, 200); res["total"] != 1.0 || len(res["data"].([]any)) != 0 {
		t.Fatal(res)
	}
	if res := c.call(key, "GET", root+"?status=available&keyword=first", nil, 200); res["total"] != 1.0 || res["data"].([]any)[0].(object)["display_status"] != "available" {
		t.Fatal(res)
	}
	scope := root + "/" + did
	for _, value := range []string{"", "other", "ALL"} {
		path := scope + "?metadata=" + value
		for _, body := range []object{c.JSON("GET", "datasets"+path, nil, 400), c.call(key, "GET", path, nil, 400)} {
			if body["code"] != "invalid_metadata" || body["message"] != "Invalid metadata value: "+value {
				t.Fatal(value, body)
			}
		}
	}
	detail := c.call(key, "GET", scope+"?metadata=without", nil, 200)
	if _, ok := detail["doc_type"]; ok || detail["data_source_info"].(object)["upload_file"].(object)["id"] != file || detail["average_segment_length"] != 42.0 {
		t.Fatal(detail)
	}
	if only := c.call(key, "GET", scope+"?metadata=only", nil, 200); len(only) != 3 || only["id"] != did {
		t.Fatal(only)
	}
	if out := c.JSON("GET", "datasets"+scope, nil, 200); out["data_source_info"].(object)["upload_file_id"] != file || out["doc_metadata"] != nil {
		t.Fatal(out)
	}
	if out := c.JSON("GET", "datasets/process-rule?document_id="+did, nil, 200); out["rules"].(object)["segmentation"].(object)["max_tokens"] != 333.0 {
		t.Fatal(out)
	}
	if out := c.JSON("GET", "datasets"+root+"/"+second+"/indexing-status", nil, 200); out["indexing_status"] != "paused" {
		t.Fatal(out)
	}
	if out := c.call(key, "GET", root+"/batch/indexing-status", nil, 200); len(out["data"].([]any)) != 2 {
		t.Fatal(out)
	}
	c.call(key, "GET", root+"/bad/indexing-status", nil, 404)
	c.call(key, "GET", "/"+other+"/documents/"+did, nil, 404)
	c.call(key, "GET", "/"+other+"/documents/"+did+"/download", nil, 404)
	if url := c.call(key, "GET", scope+"/download", nil, 200)["url"].(string); !strings.Contains(url, file) {
		t.Fatal(url)
	}
	body := `{"document_ids":["` + did + `","` + second + `"]}`
	raw := c.Do("POST", "/console/api/datasets"+root+"/download-zip", "application/json", strings.NewReader(body), 200)
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) != 2 || z.File[1].Name != "旧文件 (1).txt" {
		t.Fatal(err)
	}
	f, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(content) != "示例" {
		t.Fatal(err, string(content))
	}
}

func TestLegacyDocumentRename(t *testing.T) {
	c := setup(t)
	db, key := c.Storage.PG, c.key()
	ds := c.call(key, "POST", "", object{"name": "文档库"}, 200)["id"].(string)
	other := c.call(key, "POST", "", object{"name": "其他库"}, 200)["id"].(string)
	file := upload(t, c, "old.txt", "original")
	did := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO documents(id,tenant_id,dataset_id,position,data_source_type,data_source_info,batch,name,created_from,created_by,indexing_status,doc_metadata)
 VALUES($1,$2,$3,1,'upload_file',$4,'b','old.txt','web',$5,'completed',
 '{"uploader":"previous","upload_date":123,"last_update_date":456,"source":"file","custom":{"n":7},"document_name":"old.txt"}')`, did, c.Tenant, ds, `{"upload_file_id":"`+file+`"}`, c.Account)
	path := func(dataset string) string { return "datasets/" + dataset + "/documents/" + did + "/rename" }
	check := func(name, metadataName string) {
		t.Helper()
		var doc, uploadName string
		var fields object
		if err := db.QueryRow(t.Context(), `SELECT d.name,u.name,d.doc_metadata FROM documents d, upload_files u WHERE d.id=$1 AND u.id=$2`, did, file).Scan(&doc, &uploadName, &fields); err != nil {
			t.Fatal(err)
		}
		if doc != name || uploadName != name || len(fields) != 6 || fields["document_name"] != metadataName || fields["uploader"] != "previous" || fields["upload_date"] != 123.0 || fields["last_update_date"] != 456.0 || fields["source"] != "file" || fields["custom"].(object)["n"] != 7.0 {
			t.Fatalf("document=%q upload=%q metadata=%v", doc, uploadName, fields)
		}
	}
	for _, bad := range []object{{}, {"name": nil}, {"name": 1}} {
		c.JSON("POST", path(ds), bad, 422)
	}
	c.JSON("POST", path(other), object{"name": "out.txt"}, 404)
	check("old.txt", "old.txt")
	pgtest.Exec(t, db, "UPDATE datasets SET built_in_field_enabled=false WHERE id=$1", ds)
	row := c.JSON("POST", path(ds), object{"name": "first.txt", "extra": true}, 200)
	if row["id"] != did || row["name"] != "first.txt" || row["process_rule_dict"] != nil {
		t.Fatal(row)
	}
	check("first.txt", "old.txt")
	pgtest.Exec(t, db, "UPDATE datasets SET built_in_field_enabled=true WHERE id=$1", ds)
	row = c.JSON("POST", path(ds), object{"name": "新文件.txt"}, 200)
	if row["id"] != did || row["name"] != "新文件.txt" || len(row["doc_metadata"].([]any)) != 5 {
		t.Fatal(row)
	}
	check("新文件.txt", "新文件.txt")
	pgtest.Exec(t, db, "ALTER TABLE upload_files ADD CONSTRAINT block_name CHECK(name <> 'reject.txt')")
	c.JSON("POST", path(ds), object{"name": "reject.txt"}, 503)
	check("新文件.txt", "新文件.txt")
}
