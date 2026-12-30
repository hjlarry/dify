package acceptance_test

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"reflect"
	"testing"
)

func TestKnowledgeUpgradeHistory(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	add := func(name string) string {
		return d.JSON("POST", "datasets", object{"name": name, "indexing_technique": "economy"}, 201)["id"].(string)
	}
	ds, hidden, other := add("Current"), add("Hidden"), add("Other")
	const list = "datasets/knowledge-fs-upgrade-jobs"
	if got := d.JSON("GET", list, nil, 200)["data"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	insert := func(tenant, dataset, status string, order int) string {
		job := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO knowledge_fs_upgrade_jobs
   (id,tenant_id,old_dataset_id,requested_by_account_id,owner_account_id,idempotency_key,snapshot_at,config_snapshot,
    permission_snapshot,app_binding_snapshot,tag_ids_snapshot,status,created_at,total_documents,completed_documents)
   VALUES($1,$2,$3,$4,$4,$1::uuid::text,'2026-01-02T01:02:03.100000','{"private":1}','{}','[]','[]',$5,
   '2026-01-02'::timestamp+$6::int*interval '1 second',3,1)`, job, tenant, dataset, d.Account, status, order)
		return job
	}
	active := insert(d.Tenant, ds, "running", 1)
	failed := insert(d.Tenant, ds, "failed", 2)
	insert(d.Tenant, ds, "succeeded", 0)
	insert(d.Tenant, hidden, "failed", 3)
	insert(d.Tenant, uuid.NewString(), "running", 4)
	foreignTenant := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Other')`, foreignTenant)
	foreign := insert(foreignTenant, ds, "failed", 5)
	pgtest.Exec(t, db, `UPDATE datasets SET maintainer=gen_random_uuid(),permission='only_me' WHERE id=$1`, hidden)
	current := func() object {
		t.Helper()
		return d.JSON("GET", "datasets?ids="+ds, nil, 200)["data"].([]any)[0].(object)["knowledge_fs_upgrade"].(object)
	}
	if info := current(); info["block_reason"] != "feature_disabled" || info["job"].(object)["id"] != active {
		t.Fatal(info)
	}
	path := "datasets/" + ds + "/knowledge-fs-upgrades/"
	job := d.JSON("GET", path+active, nil, 200)
	if job["snapshot_at"] != "2026-01-02T01:02:03.100000" || job["total_documents"] != 3.0 || job["completed_documents"] != 1.0 || len(job) != 13 {
		t.Fatal(job)
	}
	d.JSON("GET", path+foreign, nil, 404)
	d.JSON("GET", path+"bad", nil, 404)
	d.JSON("GET", "datasets/"+other+"/knowledge-fs-upgrades/"+active, nil, 404)
	stop()
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.start("api")
	if info := current(); info["block_reason"] != "upgrade_in_progress" || info["can_retry"] != false {
		t.Fatal(info)
	}
	if rows := d.JSON("GET", list, nil, 200)["data"].([]any); len(rows) != 2 || rows[0].(object)["id"] != failed || rows[1].(object)["id"] != active {
		t.Fatal(rows)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_upgrade_jobs SET status='succeeded',stage='completed',completed_at=now() WHERE id=$1`, active)
	if info := current(); info["job"].(object)["id"] != failed || info["can_retry"] != true || info["can_upgrade"] != true || info["block_reason"] != "retry_required" {
		t.Fatal(info)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_upgrade_jobs SET status='succeeded',stage='completed' WHERE id=$1`, failed)
	if info := current(); info["can_upgrade"] != true || info["can_retry"] != false || info["block_reason"] != nil {
		t.Fatal(info)
	}
}

func TestKnowledgeUpgradePreparation(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, pluginVectorDaemon(t))
	stop := d.start("api")
	d.Login()
	ds := d.JSON("POST", "datasets", object{"name": "Classic", "indexing_technique": "economy"}, 201)["id"].(string)
	path := "datasets/" + ds + "/knowledge-fs-upgrades"
	get := func() object { return d.JSON("GET", path, nil, 200) }
	if row := get(); row["block_reason"] != "feature_disabled" || row["models"] != nil || len(row) != 5 {
		t.Fatal(row)
	}
	stop()
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.start("api")
	pgtest.Exec(t, db, `UPDATE datasets SET embedding_model_provider='demo',embedding_model='vector',
 retrieval_model='{"reranking_model":{"reranking_provider_name":"demo","reranking_model_name":"obsolete"}}' WHERE id=$1`, ds)
	row := get()
	if row["can_upgrade"] != true || row["job"] != nil || row["block_reason"] != nil {
		t.Fatal(row)
	}
	models := row["models"].(object)
	for slot, reason := range map[string]string{"reasoning": "missing", "embedding": "no-configure", "rerank": "not_found"} {
		v := models[slot].(object)
		if v["available"] != false || v["unavailable_reason"] != reason {
			t.Fatal(slot, v)
		}
	}
	d.openModel()
	d.JSON("POST", current+"default-model", object{"model_settings": []object{
		{"provider": "langgenius/demo/demo", "model": "test-chat", "model_type": "llm"},
		{"provider": "langgenius/demo/demo", "model": "vector", "model_type": "text-embedding"},
		{"provider": "langgenius/demo/demo", "model": "ranking", "model_type": "rerank"},
	}}, 200)
	models = get()["models"].(object)
	for slot, source := range map[string]string{"reasoning": "workspace_default", "embedding": "legacy", "rerank": "workspace_default"} {
		v := models[slot].(object)
		if v["available"] != true || v["unavailable_reason"] != nil || v["source"] != source {
			t.Fatal(slot, v)
		}
	}
	if models["embedding"].(object)["value"].(object)["provider"] != "demo" || models["rerank"].(object)["value"].(object)["model"] != "ranking" {
		t.Fatal(models)
	}
	pgtest.Exec(t, db, `UPDATE datasets SET provider='external' WHERE id=$1`, ds)
	if got := get(); got["models"] != nil || got["block_reason"] != "unsupported_dataset_provider" {
		t.Fatal(got)
	}
}

func (d *deployment) upgradeRequest(path, key string, body any, want int) object {
	d.T.Helper()
	path = "/console/api/" + path
	headers := d.consoleHeaders(path)
	if key != "" {
		headers["Idempotency-Key"] = key
	}
	if body == nil {
		headers["Content-Type"] = ""
	}
	b, _ := d.service("", "POST", path, body, want, headers)
	var v object
	if json.Unmarshal(b, &v) != nil {
		d.T.Fatalf("invalid upgrade response %s", b)
	}
	return v
}
func TestKnowledgeUpgradeRequests(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, pluginVectorDaemon(t))
	stop := d.start("api")
	d.Login()
	dataset := func(name string) string {
		return d.JSON("POST", "datasets", object{"name": name, "indexing_technique": "economy"}, 201)["id"].(string)
	}
	id, other := dataset("Original"), dataset("Another")
	path := func(ds string) string { return "datasets/" + ds + "/knowledge-fs-upgrades" }
	const key = "upgrade-original"
	post := func(body any, code int) object { return d.upgradeRequest(path(id), key, body, code) }
	post(nil, 404)
	stop()
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.start("api")
	d.upgradeRequest(path(id), "bad", nil, 400)
	for _, input := range []any{object{"oops": true}, object{"models": object{"embedding": object{}}}, []any{}} {
		if v := post(input, 400); v["message"] != "Invalid upgrade model selection" {
			t.Fatal(v)
		}
	}
	v := post(nil, 422)
	issues := v["details"].(object)["issues"].([]any)
	if v["code"] != "knowledge_fs_upgrade_models_unavailable" || len(issues) != 3 {
		t.Fatal(v)
	}
	for i, slot := range []string{"embedding", "rerank", "reasoning"} {
		if !reflect.DeepEqual(issues[i], object{"field": slot, "reason": "missing", "provider": nil, "model": nil}) {
			t.Fatal(issues)
		}
	}
	d.openModel()
	d.JSON("POST", current+"default-model", object{"model_settings": []object{
		{"provider": "langgenius/demo/demo", "model": "test-chat", "model_type": "llm"},
		{"provider": "langgenius/demo/demo", "model": "vector", "model_type": "text-embedding"},
		{"provider": "langgenius/demo/demo", "model": "ranking", "model_type": "rerank"},
	}}, 200)
	pick := func(m string) object { return object{"provider": "demo", "model": m} }
	choices := object{"embedding": pick("vector"), "rerank": pick("removed"), "reasoning": pick("test-chat")}
	body := object{"models": choices}
	if fields := post(body, 422)["details"].(object)["issues"].([]any); len(fields) != 1 || fields[0].(object)["field"] != "rerank" {
		t.Fatal(fields)
	}
	job := post(nil, 202)
	if len(job) != 13 || job["old_dataset_id"] != id || job["stage"] != "validating" || job["status"] != "queued" {
		t.Fatal(job)
	}
	ref := job["id"].(string)
	post(body, 409)
	choices["rerank"] = pick("ranking")
	if v := post(body, 202); !reflect.DeepEqual(v, job) {
		t.Fatal(job, v)
	}
	d.upgradeRequest(path(other), key, body, 409)
	if again := d.upgradeRequest(path(id), "another-key", body, 202); again["id"] != ref {
		t.Fatal(again)
	}
	d.upgradeRequest(path(other)+"/"+ref, "", nil, 404)
	retry := func(code int) object { return d.upgradeRequest(path(id)+"/"+ref, "", nil, code) }
	pgtest.Exec(t, db, `UPDATE knowledge_fs_upgrade_jobs SET status='running',stage='creating_sources',celery_task_id='current' WHERE id=$1`, ref)
	if v := retry(202); len(v) != 2 || v["id"] != ref || v["status"] != "queued" {
		t.Fatal(v)
	}
	if v := post(nil, 202); v["status"] != "running" {
		t.Fatal(v)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_upgrade_jobs SET updated_at=now()-interval '12 minutes' WHERE id=$1`, ref)
	retry(202)
	if v := post(nil, 202); v["status"] != "queued" || v["stage"] != "creating_sources" {
		t.Fatal(v)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_upgrade_jobs SET status='failed',last_error_code='failed',completed_at=now() WHERE id=$1`, ref)
	retry(202)
	if v := post(nil, 202); v["last_error_code"] != nil || v["completed_at"] != nil || v["status"] != "queued" {
		t.Fatal(v)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_upgrade_jobs SET status='succeeded' WHERE id=$1`, ref)
	retry(409)
	otherJob := d.upgradeRequest(path(other), "second-key", body, 202)
	if otherJob["old_dataset_id"] != other || otherJob["id"] == ref {
		t.Fatal(otherJob)
	}
}
