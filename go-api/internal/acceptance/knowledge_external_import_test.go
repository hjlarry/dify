//go:build knowledgeinterop && elasticinterop

package acceptance_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

// The mock plugin returns the selected website page and semantic boundaries.
// The real API, compiler, storage and vector adapters handle both.
func importDaemon(t *testing.T, splitUnits bool) *mock.Daemon {
	t.Helper()
	src, vec := sourceDaemon(t), pluginVectorDaemon(t)
	sources, _ := url.Parse(src.URL)
	models, _ := url.Parse(vec.URL)
	sourceProxy := httputil.NewSingleHostReverseProxy(sources)
	modelProxy := httputil.NewSingleHostReverseProxy(models)
	unit := regexp.MustCompile(`u-[0-9]{6}-[0-9]{6}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "datasource") {
			sourceProxy.ServeHTTP(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/dispatch/rerank/invoke") {
			var call struct{ Data struct{ Docs []string } }
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil || len(call.Data.Docs) == 0 {
				t.Error("missing rerank candidates", err)
				http.Error(w, "no docs", 400)
				return
			}
			mock.Send(w, object{"model": "ranking", "docs": []object{{"index": 0, "text": call.Data.Docs[0], "score": 0.98}}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/dispatch/llm/invoke") {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				return
			}
			ids := unit.FindAllString(string(b), -1)
			if len(ids) > 0 {
				chunk := func(first, last string) object {
					return object{"startUnitId": first, "endUnitId": last, "entities": []any{}, "relations": []any{}, "sectionPath": nil, "sectionSummary": nil}
				}
				chunks := []object{chunk(ids[0], ids[len(ids)-1])}
				// A long document gets one chunk for each distinct source unit.
				// The prompt also repeats the first and last ID in instructions.
				if splitUnits {
					slices.Sort(ids)
					chunks = nil
					for _, id := range slices.Compact(ids) {
						chunks = append(chunks, chunk(id, id))
					}
				}
				payload, _ := json.Marshal(object{"chunks": chunks})
				mock.Send(w, mock.Delta(0, string(payload), "stop", object{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7}))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
		}
		modelProxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	src.URL = server.URL
	return src
}

func externalSpaceInput(name, slug, key string) object {
	model := func(name string) object {
		return object{"pluginId": "langgenius/demo", "provider": "demo", "model": name}
	}
	return object{"name": name, "slug": slug, "idempotency_key": key,
		"embedding": model("vector"), "retrieval": object{"defaultMode": "fast", "topK": 10, "reasoningModel": model("test-chat"), "rerank": object{"enabled": true, "model": model("ranking")}, "scoreThreshold": object{"enabled": false}},
	}
}

func TestKnowledgeFSExternalImport(t *testing.T) {
	host := os.Getenv("KNOWLEDGE_FS_TEST_ELASTICSEARCH_HOST")
	if host == "" {
		t.Fatal("set KNOWLEDGE_FS_TEST_ELASTICSEARCH_HOST to an isolated Elasticsearch cluster")
	}
	db := pgtest.Open(t)
	d := isolated(t, db, importDaemon(t, false))
	pool := startExternalKnowledge(t, d, host)
	d.openModel()
	d.bindSource("web")
	input := externalSpaceInput("Source import", "initial-import", "first-page")
	input["initial_source"] = object{"kind": "website_crawl", "name": "Demo", "provider": "web", "pluginId": sourcePluginID, "datasource": "entry", "parameters": object{"url": "https://unit.test"}, "root_url": "https://unit.test", "crawl_options": object{}, "selection": []object{{"source_url": "https://unit.test"}}}
	created := d.JSON("POST", "knowledge-fs/spaces", input, 202)
	if created["model_setup_required"] != false || created["state"] != "provisioning" {
		t.Fatal(created)
	}
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL=http://127.0.0.1:1", "ENTERPRISE_API_SECRET_KEY=local-enterprise")
	stop := d.start("worker")
	var state, workflow, remote string
	wait := func(what string, check func() bool) {
		t.Helper()
		d.await(what, func() bool {
			err := db.QueryRow(t.Context(), `SELECT j.state,j.workflow_id,coalesce(c.knowledge_space_id::text,'')
    FROM go_knowledge_fs_initial_sources j JOIN knowledge_fs_control_spaces c ON c.id=j.control_space_id WHERE j.operation_id=$1`, created["operation_id"]).Scan(&state, &workflow, &remote)
			if err != nil || state == "failed" {
				t.Fatal(what, err, state, workflow)
			}
			return check()
		})
	}
	wait("initial source submission", func() bool { return workflow != "" })
	wait("compiled website", func() bool { return state == "completed" })
	stop()
	var published int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM document_compilation_attempts WHERE knowledge_space_id=$1 AND run_state='succeeded' AND checkpoint='published'`, remote).Scan(&published); err != nil || published != 1 {
		t.Fatal(err, published)
	}
	if again := d.JSON("POST", "knowledge-fs/spaces", input, 202); again["state"] != "active" || again["operation_id"] != created["operation_id"] {
		t.Fatal(again)
	}

	base := "spaces/" + created["control_space_id"].(string) + "/sources"
	list := d.spaceRequest("", "GET", base, nil, "", 200)
	id := list["data"].([]any)[0].(object)["id"].(string)
	sourcePath := base + "/" + id
	run := d.spaceRequest("", "POST", sourcePath+"/async-import", object{"kind": "website-crawl-import", "sourceUrls": []string{"https://unit.test"}, "syncPolicy": object{"enabled": false, "mode": "manual"}}, "new-import-key", 202)

	src := d.spaceRequest("", "GET", sourcePath, nil, "", 200)
	pending, _ := src["metadata"].(object)["pendingImport"].(object)
	if pending["workflowId"] != run["id"] || src["status"] != "syncing" {
		t.Fatal(pending)
	}
	restart := d.start("worker")
	d.await("second import and saved sync policy", func() bool {
		src = d.spaceRequest("", "GET", sourcePath, nil, "", 200)
		last, _ := src["metadata"].(object)["lastImport"].(object)
		if last != nil && last["state"] != "completed" {
			t.Fatal(last)
		}
		if src["status"] != "active" || last["workflowId"] != run["id"] {
			return false
		}
		saved := d.spaceRequest("", "GET", sourcePath+"/sync-policy", nil, "", 200)
		return saved["enabled"] == false && saved["mode"] == "manual" && saved["revision"].(float64) > last["policyRevision"].(float64)
	})
	restart()

	// Moving only the trailing slash leaves the selected website unchanged.
	edit := object{"name": "已改名", "selection": object{"kind": "website_crawl", "sourceUrls": []string{"https://unit.test/"}}, "sync_policy": object{"mode": "manual", "enabled": false}}
	plain := d.spaceRequest("", "PATCH", sourcePath, edit, "", 200)
	if plain["name"] != "已改名" || plain["sync_workflow"] != nil {
		t.Fatal("rename started another crawl")
	}
	// The fixture datasource expects the same exact URL it advertises.
	edit["selection"].(object)["sourceUrls"] = []string{"https://unit.test"}
	edit["metadata"] = object{"modified": true}
	updated := d.spaceRequest("", "PATCH", sourcePath, edit, "", 200)
	started, ok := updated["sync_workflow"].(object)
	if !ok || started["id"] == run["id"] {
		t.Fatal("content change did not start another run")
	}
	finish := d.start("worker")
	d.await("updated selection import", func() bool {
		final := d.spaceRequest("", "GET", sourcePath, nil, "", 200)
		meta := final["metadata"].(object)
		last, _ := meta["lastImport"].(object)
		return final["status"] == "active" && meta["modified"] == true && last["workflowId"] == started["id"] && last["state"] == "completed"
	})
	finish()

	control := created["control_space_id"].(string)
	root := "knowledge-fs/spaces/" + control
	d.JSON("PUT", root+"/external-access", object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": true, "personal_agent_enabled": false}, 200)
	datasetKey := d.JSON("POST", "datasets/api-keys", object{"knowledge_space_ids": []string{control}}, 200)["token"].(string)
	v1 := "/v1/" + root
	spacePath := "spaces/" + control

	docID := d.checkImportedDocument(datasetKey, spacePath)
	d.checkQualityReplay(datasetKey, spacePath, docID)
	d.checkWorkflowMiss(pool, control, remote)
	d.checkQueryStreams(datasetKey, spacePath)
	d.checkResearchTask(datasetKey, spacePath)
	d.checkReindexRetry(datasetKey, spacePath, docID)
	d.checkSmallUpload(datasetKey, spacePath)
	d.checkDocumentUploads(datasetKey, spacePath)
	d.checkProfileMigration(datasetKey, spacePath, input["retrieval"].(object))
	d.checkClassicHandoff()
	d.checkUpgradedSources()

	// A dataset key must be able to follow its own deletion across a
	// worker restart. Replay before dispatch must resolve to the same job.
	current := d.spaceRequest(datasetKey, "GET", sourcePath, nil, "", 200)
	rev := object{"expectedRevision": current["version"]}
	issue := func() object { return d.spaceRequest(datasetKey, "DELETE", sourcePath, rev, "source-cleanup-key", 202) }
	first := issue()
	job := first["job"].(object)
	if first["status_url"] != d.URL+v1+"/deletion-jobs/"+job["id"].(string) || job["target_id"] != id || job["mode"] != "cascade" {
		t.Fatal(first)
	}
	if issue()["job"].(object)["id"] != job["id"] {
		t.Fatal("duplicate deletion")
	}
	stopDelete := d.start("worker")
	d.await("durable deletion", func() bool {
		row := d.spaceRequest(datasetKey, "GET", spacePath+"/deletion-jobs/"+job["id"].(string), nil, "", 200)
		if row["run_state"] == "failed" {
			t.Fatal(row)
		}
		return row["run_state"] == "completed"
	})
	stopDelete()
	if list := d.spaceRequest(datasetKey, "GET", base, nil, "", 200); len(list["data"].([]any)) != 0 {
		t.Fatal("source still present")
	}
}
func (d *deployment) checkImportedDocument(token, space string) string {
	d.T.Helper()
	get := func(path string) object { return d.spaceRequest(token, "GET", space+path, nil, "", 200) }
	first := func(path string) object {
		rows := get(path)["data"].([]any)
		if len(rows) == 0 {
			d.T.Fatalf("missing %s after publication", path)
		}
		return rows[0].(object)
	}
	asset := first("/documents")["id"].(string)
	doc := first("/logical-documents")["id"].(string)
	ref := get("/document-references/resolve?document_asset_id=" + asset + "&document_asset_version=1")
	if ref["document_id"] != doc || ref["revision"] != 1.0 {
		d.T.Fatal(ref)
	}
	if get("/documents/" + asset + "/outline")["document_asset_id"] != asset {
		d.T.Fatal("unrelated outline")
	}
	path := "/documents/" + doc + "/revisions"
	if rev := first(path); rev["document_asset_id"] != asset || rev["state"] != "active" {
		d.T.Fatal(rev)
	}
	chunks := path + "/1/chunks"
	chunk := get(chunks + "/" + first(chunks)["id"].(string))
	if chunk["document_id"] != doc || chunk["ordinal"] != 0.0 || chunk["kind"] != "chunk" {
		d.T.Fatal(chunk)
	}
	tasks := "/logical-documents/" + doc + "/processing-tasks"
	task := get(tasks + "/" + first(tasks)["id"].(string))
	if task["stage"] != "published" || task["state"] != "succeeded" {
		d.T.Fatal(task)
	}
	if len(get("/background-tasks")["data"].([]any)) < 1 {
		d.T.Fatal("no background tasks")
	}
	return doc
}
func (d *deployment) checkReindexRetry(token, space, doc string) {
	d.T.Helper()
	request := func() object {
		return d.spaceRequest(token, "POST", space+"/documents/reindex", object{"document_ids": []string{doc}}, "reindex-live-key", 202)
	}
	result := request()
	bulk := result["bulk_job_id"].(string)
	if request()["bulk_job_id"] != bulk {
		d.T.Fatal("duplicate reindex")
	}
	item := result["items"].([]any)[0].(object)
	job := item["compilation_job"].(object)["id"].(string)
	path := space + "/jobs/" + job
	if row := d.spaceRequest(token, "GET", path, nil, "", 200); row["stage"] != "queued" {
		d.T.Fatal(row)
	}
	if row := d.spaceRequest("", "DELETE", path, nil, "", 200); row["stage"] != "canceled" {
		d.T.Fatal(row)
	}
	if row := d.spaceRequest(token, "POST", path+"/retry", nil, "", 200); row["id"] != job || row["stage"] != "queued" {
		d.T.Fatal(row)
	}
	stop := d.start("worker")
	defer stop()
	d.await("retried document publication", func() bool {
		status := d.spaceRequest(token, "GET", space+"/bulk-jobs/"+bulk, nil, "", 200)
		if status["status"] == "failed" {
			d.T.Fatal(status)
		}
		// A completed batch can still have a publication in progress.
		if status["status"] != "completed" {
			return false
		}
		row := d.spaceRequest(token, "GET", path, nil, "", 200)
		if row["stage"] == "failed" || row["stage"] == "canceled" {
			d.T.Fatal(row)
		}
		return row["stage"] == "published"
	})
}

func (d *deployment) checkSmallUpload(token, space string) {
	d.T.Helper()
	body := []byte("body")
	sum := sha256.Sum256(body)
	root := space + "/upload-sessions"
	session := d.spaceRequest("", "POST", root, object{"fileName": "file.md", "expectedSizeBytes": len(body), "contentType": "text/markdown", "checksumSha256Base64": base64.StdEncoding.EncodeToString(sum[:])}, "create-upload-key", 201)["session"].(object)
	id := session["id"].(string)
	sent := d.consoleArchive("knowledge-fs/"+root+"/"+id+"/small-file", "file.md", body, 200)["session"].(object)
	if sent["status"] != "completed" || sent["id"] != id {
		d.T.Fatal(sent)
	}
	d.checkUploadedPublication(token, space, sent["document_asset_id"].(string), sent["compilation_job_id"].(string), body)
}
func (d *deployment) checkUploadedPublication(token, space, asset, job string, body []byte) {
	d.T.Helper()
	stop := d.start("worker")
	defer stop()
	d.awaitUploadedPublication(token, space, asset, job, body)
}

func (d *deployment) awaitUploadedPublication(token, space, asset, job string, body []byte) {
	d.T.Helper()
	d.await("uploaded file publication", func() bool {
		row := d.spaceRequest(token, "GET", space+"/jobs/"+job, nil, "", 200)
		if row["stage"] == "failed" || row["stage"] == "canceled" {
			d.T.Fatal(row)
		}
		return row["stage"] == "published"
	})
	ref := d.spaceRequest(token, "GET", space+"/document-references/resolve?document_asset_id="+asset+"&document_asset_version=1", nil, "", 200)
	got, _ := d.spaceHTTP("", "GET", space+"/logical-documents/"+ref["document_id"].(string)+"/download", nil, "", 200)
	if !bytes.Equal(got, body) {
		d.T.Fatalf("downloaded %q, want %q", got, body)
	}
}

func (d *deployment) checkDocumentUploads(datasetKey, spacePath string) {
	d.T.Helper()
	t := d.T
	content := []byte("# Stage\n\nClaimed file")
	staged := d.consoleArchive("knowledge-fs/uploads", "Staged.md", content, 201)
	claim := func() object {
		return d.spaceRequest("", "POST", spacePath+"/documents", object{"upload_id": staged["id"]}, "", 202)
	}
	accepted := claim()
	if accepted["status"] != "accepted" || accepted["upload_id"] != staged["id"] {
		t.Fatal(accepted)
	}
	if next := claim(); next["document_asset_id"] != accepted["document_asset_id"] || next["compilation_job_id"] != accepted["compilation_job_id"] {
		t.Fatal(next)
	}
	d.checkUploadedPublication(datasetKey, spacePath, accepted["document_asset_id"].(string), accepted["compilation_job_id"].(string), content)
	immediate := []byte("# Inline\n\nUploaded directly")
	direct := d.consoleArchive("knowledge-fs/"+spacePath+"/documents", "Direct.md", immediate, 202)
	if direct["logical_document_id"] != direct["logical_document"].(object)["id"] || direct["document_revision"] != 1.0 {
		t.Fatal(direct)
	}
	d.checkUploadedPublication(datasetKey, spacePath, direct["asset"].(object)["id"].(string), direct["compilation_job"].(object)["id"].(string), immediate)
}

func (d *deployment) checkQualityReplay(token, space, doc string) {
	d.T.Helper()
	first := func(page object) object {
		rows := page["data"].([]any)
		if len(rows) != 1 {
			d.T.Fatal(page)
		}
		return rows[0].(object)
	}
	get := func(path string) object { return d.spaceRequest("", "GET", space+path, nil, "", 200) }
	question := "Where can I find more information?"
	chunk := first(get("/documents/" + doc + "/revisions/1/chunks"))
	evidence := chunk["text"]
	bulk := d.spaceRequest("", "POST", space+"/golden-questions/bulk-import", object{"rows": []any{object{"question": question, "evidence": evidence}}}, "", 201)
	if bulk["active_count"] != 1.0 || bulk["items"].([]any)[0].(object)["expected_evidence_id"] != chunk["id"] {
		d.T.Fatal(bulk)
	}
	const replays = "/quality/replay-runs"
	request := func(status int) object {
		return d.spaceRequest("", "POST", space+replays, object{"selection": "all-active", "mode": "fast"}, "replay-live-14", status)
	}
	run := request(202)
	// The pinned SQL repository compares capability_grant_id as well as
	// the fingerprint. A new grant conflicts without creating a second run.
	request(409)
	if first(get(replays))["id"] != run["id"] {
		d.T.Fatal("duplicate replay")
	}
	detail := replays + "/" + run["id"].(string) + "?evidence_item_id=" + run["items"].([]any)[0].(object)["id"].(string)
	stop := d.start("worker")
	d.await("quality replay publication", func() bool {
		state := get(detail)
		switch state["state"] {
		case "queued", "running":
			return false
		}
		if state["state"] != "passed" || state["summary"].(object)["hit_rate"] != 1.0 {
			d.T.Fatal(state)
		}
		diff := state["items"].([]any)[0].(object)["result"].(object)["evidence_diff"].(object)
		if diff["matched_count"] != 1.0 || diff["evidence_items"].([]any)[0].(object)["text"] != evidence {
			d.T.Fatal(diff)
		}
		return true
	})
	stop()
	trace := first(get("/traces"))["id"].(string)
	if get("/traces/" + trace)["query"] != question {
		d.T.Fatal("wrong replay trace")
	}
	if page := d.spaceRequest(token, "GET", space+"/traces", nil, "", 200); len(page["data"].([]any)) != 0 {
		d.T.Fatal("interactive trace was visible to a dataset key")
	}
	cases := space + "/quality/bad-cases"
	report := d.spaceRequest("", "POST", cases, object{"trace_id": trace, "reason": "test reproduction"}, "", 201)
	path := cases + "/" + report["id"].(string)
	if ref := d.spaceRequest("", "GET", path+"/trace-reference", nil, "", 200); ref["trace_id"] != trace {
		d.T.Fatal(ref)
	}
	change := object{"expected_revision": report["revision"], "status": "dismissed", "reason": "checked manually"}
	if row := d.spaceRequest("", "PATCH", path, change, "", 200); row["status"] != "dismissed" {
		d.T.Fatal(row)
	}
}

func (d *deployment) checkProfileMigration(token, space string, profile object) {
	d.T.Helper()
	path := space + "/settings"
	before := d.spaceRequest(token, "GET", path, nil, "", 200)
	initial := before["active_profile_revisions"].(object)
	profile["topK"] = 6
	out := d.spaceRequest("", "PATCH", path, object{"expectedRevision": before["revision"], "retrieval": profile}, "", 200)
	mid := out["migration"].(object)["id"].(string)
	if out["settings"].(object)["revision"] != before["revision"] {
		d.T.Fatal("premature settings update")
	}
	stop := d.start("worker")
	defer stop()
	d.await("retrieval profile activation", func() bool {
		migration := d.spaceRequest(token, "GET", path+"/migrations/"+mid, nil, "", 200)
		switch migration["run_state"] {
		case "queued", "running":
			return false
		}
		if migration["run_state"] != "succeeded" || migration["checkpoint"] != "activated" {
			d.T.Fatal(migration)
		}
		return true
	})
	after := d.spaceRequest("", "GET", path, nil, "", 200)
	current := after["active_profile_revisions"].(object)
	if current["retrieval"] == initial["retrieval"] || current["embedding"] != initial["embedding"] || after["retrieval"].(object)["top_k"] != 6.0 {
		d.T.Fatal(after)
	}
}

func (d *deployment) checkResearchTask(token, space string) {
	d.T.Helper()
	path := space + "/research-tasks"
	input := object{"query": "What changed about the page?", "mode": "fast", "top_k": 3}
	plan := d.spaceRequest(token, "POST", path+"/plan", input, "", 200)
	if plan["strategy_version"] != "research-dry-run-planner-v1" || plan["query"] != input["query"] {
		d.T.Fatal(plan)
	}
	cancelled := d.spaceRequest("", "POST", path, input, "", 202)
	if row := d.spaceRequest("", "DELETE", path+"/"+cancelled["id"].(string), nil, "", 200); row["stage"] != "canceled" {
		d.T.Fatal(row)
	}
	control := strings.TrimPrefix(space, "spaces/")
	cap := d.spaceRequest("", "POST", "tasks/"+cancelled["id"].(string)+"/stream-capability", object{"control_space_id": control}, "", 200)
	streamToken := cap["token"].(string)
	data, h := d.service(streamToken, "GET", strings.TrimPrefix(cap["url"].(string), d.URL), nil, 200, map[string]string{"X-Trace-Id": streamTrace(d.T, streamToken)})
	if !strings.HasPrefix(h.Get("Content-Type"), "text/event-stream") || !bytes.Contains(data, []byte("event: research_task.progress")) {
		d.T.Fatal("missing research task progress")
	}
	created := d.spaceRequest(token, "POST", path, input, "service-create-research", 202)
	task := path + "/" + created["id"].(string)
	if row := d.spaceRequest(token, "POST", task+"/resume", nil, "", 200); row["stage"] != "queued" {
		d.T.Fatal(row)
	}
	stop := d.start("worker")
	d.await("research task publication", func() bool {
		row := d.spaceRequest(token, "GET", task, nil, "", 200)
		switch row["stage"] {
		case "completed":
			return true
		case "failed", "paused", "canceled":
			d.T.Fatal(row)
		}
		return false
	})
	stop()
	page := d.spaceRequest(token, "GET", task+"/partials?limit=5", nil, "", 200)
	if len(page["data"].([]any)) == 0 {
		d.T.Fatal(page)
	}
}

func (d *deployment) checkQueryStreams(datasetKey, space string) {
	d.T.Helper()
	for _, key := range []string{"", datasetKey} {
		grant := d.spaceRequest(key, "POST", space+"/queries/admission", object{"query": "What changed about the page?", "mode": "fast"}, "", 200)
		trace := grant["trace_id"].(string)
		body, h := d.service(grant["token"].(string), "POST", strings.TrimPrefix(grant["url"].(string), d.URL), grant["request"], 200, map[string]string{"X-Trace-Id": trace})
		if !strings.HasPrefix(h.Get("Content-Type"), "text/event-stream") || !bytes.Contains(body, []byte("event: answer.delta")) || !bytes.Contains(body, []byte("event: answer.done")) || h.Get("X-Trace-Id") != trace || h.Get("X-Query-Run-Id") == "" || !bytes.Contains(body, []byte(h.Get("X-Query-Run-Id"))) {
			d.T.Fatal("incomplete KnowledgeFS query stream", len(body), h.Get("X-Trace-Id") == trace, h.Get("X-Query-Run-Id") != "", regexp.MustCompile("event: [^\\n]+").FindAllString(string(body), -1))
		}
	}
}

func (d *deployment) checkClassicHandoff() {
	d.T.Helper()
	t, db := d.T, d.Storage.PG
	ds := d.JSON("POST", "datasets", object{"name": "Legacy 小组", "indexing_technique": "economy", "permission": "only_me"}, 201)["id"].(string)
	content := []byte("Classic upgrade file with the supported contents.")
	uf := d.consoleArchive("files/upload", "readme.txt", content, 201)["id"].(string)
	disabled := d.consoleArchive("files/upload", "hidden.txt", []byte("Hidden Classic document."), 201)["id"].(string)
	pgtest.Exec(t, db, `INSERT INTO documents(id,tenant_id,dataset_id,"position",data_source_type,data_source_info,batch,name,created_from,created_by,indexing_status,enabled,doc_metadata)
 SELECT gen_random_uuid(),tenant_id,id,1,'upload_file',json_build_object('upload_file_id',$2::text)::text,'batch','readme.txt','upload_file',created_by,'completed',true,'{"city":"Beijing","visit":1735689600,"upload_date":1}'::jsonb FROM datasets WHERE id=$1
 UNION ALL SELECT gen_random_uuid(),tenant_id,id,2,'upload_file',json_build_object('upload_file_id',$3::text)::text,'batch','hidden.txt','upload_file',created_by,'completed',false,'{"city":"Chengdu"}'::jsonb FROM datasets WHERE id=$1`, ds, uf, disabled)
	pgtest.Exec(t, db, `INSERT INTO dataset_metadatas(tenant_id,dataset_id,name,type,created_by) SELECT tenant_id,id,'city','string',created_by FROM datasets WHERE id=$1 UNION ALL SELECT tenant_id,id,'visit','time',created_by FROM datasets WHERE id=$1`, ds)
	pick := func(v string) object { return object{"provider": "demo", "model": v} }
	path := "datasets/" + ds + "/knowledge-fs-upgrades"
	payload := object{"models": object{"embedding": pick("vector"), "rerank": pick("ranking"), "reasoning": pick("test-chat")}}
	upgradeJob := d.upgradeRequest(path, "upgrade-classic", payload, 202)
	ref := upgradeJob["id"].(string)
	stopUp := d.start("worker")
	d.await("upgrade provisioned", func() bool {
		v := d.JSON("GET", path+"/"+ref, nil, 200)
		if v["status"] == "failed" {
			t.Fatal(v)
		}
		if v["stage"] != "waiting_for_space" {
			return false
		}
		var active bool
		err := db.QueryRow(t.Context(), "SELECT state='active' FROM knowledge_fs_control_spaces WHERE id=$1", v["new_control_space_id"]).Scan(&active)
		return err == nil && active
	})
	stopUp()
	resume := d.start("worker")
	defer resume()
	d.await("upgrade initial handoff", func() bool {
		view := d.JSON("GET", path+"/"+ref, nil, 200)
		if view["status"] == "failed" {
			t.Fatal("upgrade failed", view)
		}
		if view["status"] == "succeeded" {
			upgradeJob = view
			return true
		}
		return false
	})
	if upgradeJob["completed_documents"] != 2.0 || upgradeJob["stage"] != "completed" {
		t.Fatal(upgradeJob)
	}
	space := "spaces/" + upgradeJob["new_control_space_id"].(string)
	var asset, compilation string
	if err := db.QueryRow(t.Context(), `SELECT d.new_document_asset_id::text,d.compilation_job_id::text FROM knowledge_fs_upgrade_documents d
 JOIN knowledge_fs_upgrade_file_leases l ON l.job_id=d.job_id AND l.old_upload_file_id=d.old_upload_file_id
 JOIN upload_files f ON f.id=l.old_upload_file_id AND f.tenant_id=d.tenant_id
 WHERE d.job_id=$1 AND d.old_upload_file_id=$2 AND d.status='succeeded' AND l.status='released'`, ref, uf).Scan(&asset, &compilation); err != nil {
		t.Fatal(err)
	}
	fields := d.spaceRequest("", "GET", space+"/metadata", nil, "", 200)["data"].([]any)
	if len(fields) != 2 {
		t.Fatal(fields)
	}
	d.awaitUploadedPublication("", space, asset, compilation, content)
	// A successful compilation may complete after the first reconciliation.
	// Let the real 60-second retry interval elapse in that case.
	d.awaitFor("upgrade document reconciliation", 90*time.Second, func() bool {
		var finished int
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM knowledge_fs_upgrade_documents WHERE job_id=$1
  AND availability_reconciled_at IS NOT NULL AND state_reconciled_at IS NOT NULL`, ref).Scan(&finished); err != nil {
			t.Fatal(err)
		}
		return finished == 2
	})
	for _, file := range []string{uf, disabled} {
		var id string
		if err := db.QueryRow(t.Context(), "SELECT new_logical_document_id::text FROM knowledge_fs_upgrade_documents WHERE job_id=$1 AND old_upload_file_id=$2", ref, file).Scan(&id); err != nil {
			t.Fatal(err)
		}
		doc := d.spaceRequest("", "GET", space+"/logical-documents/"+id, nil, "", 200)
		meta := doc["user_metadata"].(object)
		if doc["enabled"] != (file == uf) || meta["upload_date"] != nil || file == disabled && meta["city"] != "Chengdu" || file == uf && (meta["city"] != "Beijing" || meta["visit"] != "2025-01-01T00:00:00Z") {
			t.Fatal("migrated document", doc["enabled"], meta)
		}
	}
	if again := d.upgradeRequest(path, "upgrade-classic", payload, 202); again["id"] != ref || again["status"] != "succeeded" {
		t.Fatal(again)
	}
}

func (d *deployment) checkUpgradedSources() {
	t, db := d.T, d.Storage.PG
	d.bindSource("firecrawl")
	selected := d.bindSource("notion_datasource")
	ds := d.JSON("POST", "datasets", object{"name": "Classic sites", "indexing_technique": "economy"}, 201)["id"].(string)
	pgtest.Exec(t, db, `INSERT INTO documents(id,tenant_id,dataset_id,"position",data_source_type,data_source_info,batch,name,created_from,created_by,indexing_status)
 SELECT gen_random_uuid(),tenant_id,id,1,'website_crawl','{"provider":"firecrawl","url":"https://unit.test"}','batch','site','upload_file',created_by,'completed' FROM datasets WHERE id=$1
 UNION ALL SELECT gen_random_uuid(),tenant_id,id,2,'notion_import',json_build_object('credential_id',$2::text,'notion_page_id','a','notion_workspace_id','s')::text,'batch','doc','upload_file',created_by,'completed' FROM datasets WHERE id=$1`, ds, selected)
	pick := func(v string) object { return object{"provider": "demo", "model": v} }
	path := "datasets/" + ds + "/knowledge-fs-upgrades"
	payload := object{"models": object{"embedding": pick("vector"), "rerank": pick("ranking"), "reasoning": pick("test-chat")}}
	ref := d.upgradeRequest(path, "upgrade-sources", payload, 202)["id"].(string)
	stop := d.start("worker")
	defer stop()
	var control string
	d.await("upgrade sites", func() bool {
		view := d.JSON("GET", path+"/"+ref, nil, 200)
		if view["status"] == "failed" {
			t.Fatal(view)
		}
		if view["status"] != "succeeded" {
			return false
		}
		control = view["new_control_space_id"].(string)
		if view["completed_sources"] != 2.0 || view["completed_documents"] != 2.0 {
			t.Fatal(view)
		}
		return true
	})
	var completed int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM knowledge_fs_upgrade_sources WHERE job_id=$1 AND new_source_id IS NOT NULL AND new_connection_id IS NOT NULL AND initial_sync_task_id IS NOT NULL AND last_error_code IS NULL", ref).Scan(&completed); err != nil || completed != 2 {
		t.Fatal("submissions", err, completed)
	}
	space := "spaces/" + control
	d.awaitFor("website and Notion identity reconciliation", 100*time.Second, func() bool {
		var n int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM knowledge_fs_upgrade_documents WHERE job_id=$1 AND state_reconciled_at IS NOT NULL", ref).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 2
	})
	d.await("both upgraded sources", func() bool {
		page := d.spaceRequest("", "GET", space+"/logical-documents", nil, "", 200)
		records := page["data"].([]any)
		if len(records) != 2 {
			return false
		}
		for _, raw := range records {
			doc := raw.(object)
			if doc["status"] != "ready" {
				return false
			}
			var original string
			err := db.QueryRow(t.Context(), `SELECT d.name FROM knowledge_fs_upgrade_documents d
    JOIN knowledge_fs_upgrade_sources s ON d.job_id=s.job_id AND s.source_key=d.source_key
    WHERE d.job_id=$1 AND d.new_logical_document_id=$2 AND s.new_source_id=$3`, ref, doc["id"], doc["source_id"]).Scan(&original)
			if err != nil || doc["title"] != original {
				t.Fatal("mismatched legacy source", err, doc["title"], original)
			}
		}
		return true
	})
}

// The pinned KnowledgeFS service accepts the workflow grants and answers the
// retrieval, but its PostgreSQL failed_queries INSERT returns 503. Verify both
// sides of this boundary without simulating a successful classification.
func (d *deployment) checkWorkflowMiss(pool *pgxpool.Pool, control, remote string) {
	t := d.T
	app, key := d.publishSpaceLookup(control)
	const query = "Which expedition mapped the coast?"
	stop := d.start("worker")
	if got := d.lookupSpace(key, query); len(got) != 0 {
		t.Fatal("tag filter did not remove the website")
	}
	const queue = "go:knowledge-fs:workflow-misses"
	pending := func(attempt int) knowledge.MissJob {
		t.Helper()
		var job knowledge.MissJob
		d.await("retry after KnowledgeFS classification failure", func() bool {
			ids, _ := d.cache.ZMembers(queue + ":due")
			if len(ids) != 1 {
				return false
			}
			body, err := d.cache.Get(queue + ":body:" + ids[0])
			if err != nil || json.Unmarshal([]byte(body), &job) != nil || job.Retries != attempt {
				return false
			}
			if !job.Valid() || job.App != app || job.Control != control || job.Event.EventID != ids[0] || job.Event.Query != query {
				t.Fatal("workflow miss lost its scope")
			}
			return true
		})
		return job
	}
	first := pending(1)
	stop()
	if _, err := d.cache.ZAdd(queue+":due", 0, first.Event.EventID); err != nil {
		t.Fatal(err)
	}
	stop = d.start("worker")
	retry := pending(2)
	stop()
	if first.Event != retry.Event {
		t.Fatal("changed the event on retry")
	}
	var traces, admitted, classified int
	err := pool.QueryRow(t.Context(), `SELECT
 (SELECT count(*) FROM answer_traces WHERE knowledge_space_id=$1 AND query=$2 AND id=$3 AND capability_grant_id IS NOT NULL),
 (SELECT count(DISTINCT grant_id) FROM capability_grants WHERE knowledge_space_id=$1 AND action='queries.failed_retrieval.capture' AND caller_kind='workflow'),
 (SELECT count(*) FROM failed_queries WHERE knowledge_space_id=$1 AND query=$2)`, remote, query, first.Event.Trace).Scan(&traces, &admitted, &classified)
	if err != nil || traces != 1 || admitted != 2 || classified != 0 {
		t.Fatal(err, traces, admitted, classified)
	}
}

// spec: knowledge-agent-access/reading-a-long-document
func TestKnowledgeFSExternalDocumentCursor(t *testing.T) {
	host := os.Getenv("KNOWLEDGE_FS_TEST_ELASTICSEARCH_HOST")
	if host == "" {
		t.Fatal("set KNOWLEDGE_FS_TEST_ELASTICSEARCH_HOST to an isolated Elasticsearch cluster")
	}
	db := pgtest.Open(t)
	d := isolated(t, db, importDaemon(t, true))
	startExternalKnowledge(t, d, host)
	d.openModel()
	const root = "knowledge-fs/spaces"
	created := d.JSON("POST", root, externalSpaceInput("Reading", "paging", "paging"), 202)
	control := created["control_space_id"].(string)
	d.env = append(d.env, "DEPLOYMENT_EDITION=ENTERPRISE", "ENTERPRISE_API_URL=http://127.0.0.1:1", "ENTERPRISE_API_SECRET_KEY=local-enterprise")
	d.start("worker")
	d.await("provisioned knowledge base", func() bool {
		var state string
		if err := db.QueryRow(t.Context(), "SELECT state FROM knowledge_fs_control_spaces WHERE id=$1", control).Scan(&state); err != nil || state == "failed" {
			t.Fatal(state, err)
		}
		return state == "active"
	})
	const sentence = "Cursor passage %03d in the reading test."
	var body strings.Builder
	for i := 1; i <= 55; i++ {
		fmt.Fprintf(&body, sentence+"\n\n", i)
	}
	uploaded := d.consoleArchive(root+"/"+control+"/documents", "Reading.md", []byte(body.String()), 202)
	doc := uploaded["logical_document_id"].(string)
	job := uploaded["compilation_job"].(object)["id"].(string)
	d.awaitFor("compiled long document", 90*time.Second, func() bool {
		row := d.spaceRequest("", "GET", "spaces/"+control+"/jobs/"+job, nil, "", 200)
		if row["stage"] == "failed" || row["stage"] == "canceled" {
			t.Fatal(row["stage"], row["failure"])
		}
		return row["stage"] == "published"
	})
	token := d.JSON("POST", "knowledge-fs/agent-access/tokens", object{"name": "Reader", "knowledge_base_ids": []string{control}}, 201)["token"].(string)
	read := func(args object) object {
		t.Helper()
		msg := object{"method": "tools/call", "jsonrpc": "2.0", "id": 1, "params": object{"name": "read_document", "arguments": args}}
		result := d.json(token, "POST", "/openapi/v1/mcp/knowledge", msg, 200)["result"].(object)
		if result["isError"] == true {
			t.Fatal(result["content"])
		}
		page := result["structuredContent"].(object)
		if page["documentId"] != doc || page["revision"] != 1.0 {
			t.Fatal("wrong document revision")
		}
		return page
	}
	first := read(object{"knowledgeBaseId": control, "documentId": doc})
	if first["nextCursor"] == nil || len(first["passages"].([]any)) != 50 {
		t.Fatal("first page", len(first["passages"].([]any)), first["nextCursor"])
	}
	last := read(object{"knowledgeBaseId": control, "documentId": doc, "revision": first["revision"], "cursor": first["nextCursor"]})
	if last["nextCursor"] != nil || len(last["passages"].([]any)) != 5 {
		t.Fatal("last page", len(last["passages"].([]any)))
	}
	seen := map[string]bool{}
	texts := map[string]bool{}
	for _, page := range []object{first, last} {
		for _, row := range page["passages"].([]any) {
			p := row.(object)
			seen[p["nodeId"].(string)] = true
			texts[strings.TrimSpace(p["text"].(string))] = true
		}
	}
	if len(seen) != 55 {
		t.Fatal("duplicate passages", len(seen))
	}
	for i := 1; i <= 55; i++ {
		if !texts[fmt.Sprintf(sentence, i)] {
			t.Fatal("missing passage", i)
		}
	}
}
