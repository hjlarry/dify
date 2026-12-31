package acceptance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func legacyVectorFixture(t *testing.T) (*deployment, string) {
	t.Helper()
	pg := pgtest.Open(t)
	d := isolated(t, pg, pluginVectorDaemon(t))
	stop := d.start("api")
	d.Login()
	d.openModel()
	stop()
	ds, binding, doc, rule := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	run := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, pg, q, args...) }
	run(`INSERT INTO dataset_collection_bindings(id,provider_name,model_name,collection_name) VALUES($1,'p','m','Shared')`, binding)
	run(`INSERT INTO datasets(id,tenant_id,name,created_by,indexing_technique,index_struct,collection_binding_id,embedding_model,embedding_model_provider)
 VALUES ($1,$2,'source',$3,'high_quality','{"type":"milvus","vector_store":{"class_prefix":"Prior"}}',$4,'vector','langgenius/demo/demo'),
 (gen_random_uuid(),$2,'basic',$3,'economy',NULL,NULL,NULL,NULL)`, ds, d.Tenant, d.Account, binding)
	run(`INSERT INTO dataset_process_rules(id,dataset_id,mode,rules,created_by) VALUES($1,$2,'hierarchical','{"parent_mode":"paragraph"}',$3)`, rule, ds, d.Account)
	run(`INSERT INTO documents(id,tenant_id,dataset_id,position,batch,name,data_source_type,created_from,created_by,indexing_status,doc_form,dataset_process_rule_id)
 VALUES($1,$2,$3,1,'b','doc','upload_file','api',$4,'completed','hierarchical_model',$5)`, doc, d.Tenant, ds, d.Account, rule)
	run(`INSERT INTO document_segments(tenant_id,dataset_id,document_id,position,content,word_count,tokens,hit_count,created_by,enabled,status,index_node_id,index_node_hash)
 VALUES($1,$2,$3,1,'parent',1,1,0,$4,true,'completed',gen_random_uuid()::text,'parent-hash')`, d.Tenant, ds, doc, d.Account)
	run(`INSERT INTO child_chunks(tenant_id,dataset_id,document_id,segment_id,position,content,word_count,created_by,index_node_id,index_node_hash)
 SELECT tenant_id,dataset_id,document_id,id,1,'child',1,created_by,gen_random_uuid()::text,'child-hash' FROM document_segments WHERE dataset_id=$1`, ds)
	return d, ds
}

func TestVectorMigrationCommand(t *testing.T) {
	d, ds := legacyVectorFixture(t)
	pg := d.Storage.PG
	var mu sync.Mutex
	var calls, prunes int
	fail := true
	points := map[string]object{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		var body object
		if r.Method != "GET" && json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("bad body")
			return
		}
		var result any = object{"status": "completed"}
		switch r.Method + " " + r.URL.Path {
		case "GET /collections/Shared":
			result = object{"config": object{"params": object{"vectors": object{"size": 2}}}}
		case "PUT /collections/Shared/index":
		case "PUT /collections/Shared/points":
			for _, v := range body["points"].([]any) {
				point := v.(object)
				payload := point["payload"].(object)
				meta := payload["metadata"].(object)
				name := payload["page_content"].(string)
				if payload["group_id"] != ds || meta["dataset_id"] != ds || meta["doc_hash"] != name+"-hash" || len(point["vector"].([]any)) != 2 {
					t.Error("wrong point")
				}
				if name == "child" && fail {
					http.Error(w, "hidden failure", 500)
					return
				}
				points[name] = point
			}
		case "POST /collections/Shared/points/scroll":
			result = object{"points": []object{points["child"], points["parent"]}}
		case "POST /collections/Shared/points/delete":
			// Migration writes defer alias cleanup until every point is verified.
			prunes++
		default:
			t.Error(r.URL)
		}
		_ = json.NewEncoder(w).Encode(object{"status": "ok", "result": result})
	}))
	defer api.Close()
	d.env = append(d.env, "VECTOR_STORE=qdrant", "QDRANT_URL="+api.URL)
	const cmd = "vdb-migrate"
	d.operatorCommand(false, "", cmd, "--scope", "unsupported")
	out := d.run("worker", cmd, "--dry-run")
	if !strings.Contains(out, `"stage":"proposed"`) || !strings.Contains(out, `"points":2`) {
		t.Fatal(out)
	}
	mu.Lock()
	if calls != 0 {
		t.Error("dry run contacted Qdrant")
	}
	mu.Unlock()
	route := func(want string) {
		t.Helper()
		var got string
		if err := pg.QueryRow(t.Context(), `SELECT index_struct::jsonb->>'type' FROM datasets WHERE id=$1`, ds).Scan(&got); err != nil || got != want {
			t.Fatal(got, want, err)
		}
	}
	route("milvus")
	out = d.operatorCommand(false, "", cmd)
	if !strings.Contains(out, `"stage":"failed_upsert"`) || strings.Contains(out, "hidden failure") {
		t.Fatal(out)
	}
	route("milvus")
	mu.Lock()
	if len(points) != 1 || prunes != 0 {
		t.Error(len(points), prunes)
	}
	fail = false
	mu.Unlock()
	out = d.run("worker", cmd, "--scope", "knowledge")
	if !strings.Contains(out, `"migrated":1`) {
		t.Fatal(out)
	}
	route("qdrant")
	mu.Lock()
	n := calls
	mu.Unlock()
	out = d.run("worker", cmd)
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(out, `"skipped":1`) || len(points) != 2 || n != calls || prunes != 0 {
		t.Fatal(out, len(points), calls)
	}
}

// Even an empty dataset needs a physical dimension before 1.21.1 can
// reopen its UGC route. Exercise the command's repository wiring.
func TestLindormEmptyMigration(t *testing.T) {
	d, ds := legacyVectorFixture(t)
	for _, table := range []string{"child_chunks", "document_segments"} {
		pgtest.Exec(t, d.Storage.PG, "DELETE FROM "+table+" WHERE dataset_id=$1", ds)
	}
	collection := "Vector_index_" + strings.ReplaceAll(ds, "-", "_") + "_Node"
	var mu sync.Mutex
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.Method != "POST" || r.URL.Path != "/ugc_index_2_flat_innerproduct/_search" || r.URL.Query().Get("routing") != strings.ToLower(collection) {
			t.Error(r.Method, r.URL)
		}
		var q object
		if json.NewDecoder(r.Body).Decode(&q) != nil {
			t.Error("invalid query")
		}
		body, _ := json.Marshal(q)
		for _, want := range []string{"metadata.dataset_id.keyword", "routing_field.keyword", "metadata.doc_id.keyword", ds, strings.ToLower(collection)} {
			if !strings.Contains(string(body), want) {
				t.Error(want, string(body))
			}
		}
		_, _ = w.Write([]byte(`{"hits":{"hits":[]}}`))
	}))
	defer srv.Close()
	d.env = append(d.env, "VECTOR_STORE=lindorm", "LINDORM_URL="+srv.URL, "LINDORM_USERNAME=test", "LINDORM_PASSWORD=local", "LINDORM_USING_UGC=true", "LINDORM_INDEX_TYPE=flat", "LINDORM_DISTANCE_TYPE=innerproduct")
	for _, expected := range []string{"migrated", "skipped"} {
		if result := d.run("worker", "vdb-migrate", "--scope", "knowledge"); !strings.Contains(result, `"`+expected+`":1`) {
			t.Fatal(result)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	var route string
	if err := d.Storage.PG.QueryRow(t.Context(), "SELECT index_struct::text FROM datasets WHERE id=$1", ds).Scan(&route); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	var obj object
	if json.Unmarshal([]byte(route), &obj) != nil || obj["using_ugc"] != true || obj["dimension"] != float64(2) || obj["index_type"] != "flat" || obj["distance_type"] != "innerproduct" || !strings.Contains(route, collection) {
		t.Fatal(route)
	}
}
