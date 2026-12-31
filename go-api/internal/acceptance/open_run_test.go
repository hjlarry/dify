package acceptance_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func (d *deployment) openModel() {
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": "open-test"}}, 201)
	d.JSON("POST", current+"default-model", object{"model_settings": []object{{"provider": mock.Provider, "model": "test-chat", "model_type": "llm"}}}, 200)
}

func (d *deployment) appResourceKey(app string) string {
	d.T.Helper()
	return d.JSON("POST", "resource-access-tokens", object{"name": "Bound", "resources": []object{{"type": "app", "id": app}}}, 201)["token"].(string)
}

func TestOpenWorkflow(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	d.openModel()
	app, service := d.publish(graphLLM)
	_, pat := d.personal(app)
	_, all := d.personal("")
	resource := d.appResourceKey(app)
	path := openPrefix + "/apps/" + app + "/workflow:run"
	read, write := d.openGrant("openapi:read", d.Tenant), d.openGrant("openapi:write", d.Tenant)
	d.json(service, "POST", path, object{}, 401)
	d.json(read, "POST", path, object{}, 403)
	d.json(d.settingsToken(), "POST", path, object{}, 403)
	if res := d.json(pat, "POST", path, object{"response_mode": "blocking", "inputs": []any{}, "user": "other"}, 422); len(res["details"].([]any)) != 3 {
		t.Fatal(res)
	}
	if res := d.json(pat, "POST", path, object{"workflow_id": "bad"}, 400); res["code"] != "bad_request" || res["message"] != "Invalid workflow_id format: 'bad'. " {
		t.Fatal(res)
	}
	missing := uuid.NewString()
	if res := d.json(pat, "POST", path, object{"workflow_id": missing}, 404); res["message"] != "Workflow not found with id: "+missing {
		t.Fatal(res)
	}
	other := d.JSON("POST", "apps", object{"name": "Not released", "mode": "workflow"}, 201)["id"].(string)
	if res := d.json(all, "POST", openPrefix+"/apps/"+other+"/workflow:run", object{}, 409); res["code"] != "app_not_published" || res["hint"] == nil {
		t.Fatal(res)
	}
	chat := d.JSON("POST", "apps", object{"name": "Chat", "mode": "chat"}, 201)["id"].(string)
	if res := d.json(all, "POST", openPrefix+"/apps/"+chat+"/workflow:run", object{}, 422); res["code"] != "app_mode_mismatch" {
		t.Fatal(res)
	}
	var version, draft string
	if err := db.QueryRow(t.Context(), `SELECT a.workflow_id::text,w.id::text FROM apps a JOIN workflows w ON w.app_id=a.id WHERE a.id=$1 AND w.version='draft'`, app).Scan(&version, &draft); err != nil {
		t.Fatal(err)
	}
	if res := d.json(pat, "POST", path, object{"workflow_id": draft}, 400); !strings.Contains(res["message"].(string), "Cannot use draft") {
		t.Fatal(res)
	}
	run := func(key string, payload object) string {
		t.Helper()
		frames := d.stream(key, "POST", path, payload)
		first, last := frames[0], frames[len(frames)-1]
		if first["event"] != "workflow_started" || last["event"] != "workflow_finished" {
			t.Fatal(first, last)
		}
		result := last["data"].(object)
		if result["status"] != "succeeded" || result["outputs"].(object)["answer"] != "hello world" || result["total_tokens"] != float64(7) {
			t.Fatal(result)
		}
		var role, actor, origin, session, workflow string
		if err := db.QueryRow(t.Context(), `SELECT created_by_role,created_by::text,triggered_from,inputs::jsonb->>'sys.user_id',workflow_id::text FROM workflow_runs WHERE app_id=$1 AND id=$2`, app, first["workflow_run_id"]).Scan(&role, &actor, &origin, &session, &workflow); err != nil {
			t.Fatal(err)
		}
		if workflow != version || origin != "app-run" {
			t.Fatal(workflow, origin)
		}
		if key == resource {
			if role != "end_user" || actor == d.Account || !strings.HasPrefix(session, "resource-token:") {
				t.Fatal(role, actor, session)
			}
		} else if role != "account" || actor != d.Account || session != d.Account {
			t.Fatal(role, actor, session)
		}
		return actor
	}
	run(pat, object{})
	run(write, object{"inputs": object{}, "workflow_id": version})
	visitor := run(resource, object{})
	stop()
	d.start("api")
	if run(resource, object{"inputs": object{}}) != visitor {
		t.Fatal("end-user changed on restart")
	}
}

func TestOpenWorkflowFiles(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	graph := `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[
 {"variable":"doc","type":"file","required":true,"allowed_file_types":["document"],"allowed_file_upload_methods":["local_file"]},
 {"variable":"pages","type":"file-list","allowed_file_types":["document"],"allowed_file_upload_methods":["local_file"],"max_length":3}
 ]}},
 {"id":"e","data":{"type":"end","outputs":[
 {"variable":"single","value_type":"file","value_selector":["s","doc"]},
 {"variable":"many","value_type":"array[file]","value_selector":["s","pages"]},
 {"variable":"system","value_type":"array[file]","value_selector":["sys","files"]}]}}
 ],"edges":[{"source":"s","target":"e"}]}`
	app, _ := d.publish(graph)
	pgtest.Exec(t, db, `UPDATE workflows SET features='{"file_upload":{"enabled":true,"number_limits":2,"allowed_file_types":["document"],"allowed_file_upload_methods":["local_file"]}}' WHERE app_id=$1`, app)
	_, key := d.personal(app)
	resource := d.appResourceKey(app)
	path := openPrefix + "/apps/" + app + "/workflow:run"
	item := uploadPart{"files[doc]", "first.txt", "one"}
	if res := d.partsJSON(key, path, 422, item, uploadPart{"inputs", "", `{"doc":"overlap"}`}); res["message"] != "files[doc]: doc is also given in inputs" {
		t.Fatal(res)
	}
	if res := d.json(key, "POST", path, object{}, 400); res["message"] != "invalid run input" {
		t.Fatal(res)
	}
	if res := d.json(key, "POST", path, object{"files": object{"doc": "bad"}}, 400); res["code"] != "upload_not_found" {
		t.Fatal(res)
	}
	if res := d.json(key, "POST", path, object{"files": object{"doc": object{}}}, 422); len(res["details"].([]any)) != 2 {
		t.Fatal(res)
	}
	verify := func(frames []object, role string) {
		t.Helper()
		last := frames[len(frames)-1]
		result := last["data"].(object)
		if last["event"] != "workflow_finished" || result["status"] != "succeeded" {
			t.Fatal(last)
		}
		outputs := result["outputs"].(object)
		single := outputs["single"].(object)
		pages, attachments := outputs["many"].([]any), outputs["system"].([]any)
		if single["filename"] != "first.txt" || len(pages) != 2 || pages[0].(object)["filename"] != "two.txt" || pages[1].(object)["filename"] != "three.txt" || len(attachments) != 1 || attachments[0].(object)["filename"] != "sys.txt" {
			t.Fatal(outputs)
		}
		var n int
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM upload_files f JOIN workflow_runs w ON w.created_by=f.created_by AND w.tenant_id=f.tenant_id AND w.created_by_role=f.created_by_role WHERE w.id=$1 AND f.created_by_role=$2`, frames[0]["workflow_run_id"], role).Scan(&n); err != nil || n != 4 {
			t.Fatal(n, err)
		}
	}
	raw, h := d.sendParts(key, path, 200, item, uploadPart{"files[pages][]", "two.txt", "two"}, uploadPart{"files[pages][]", "three.txt", "three"}, uploadPart{"attachments[]", "sys.txt", "sys"})
	verify(d.events(raw, h), "account")
	transfer := func(name string) string { return d.transferFile(resource, uploadPart{"file", name, "hello"}) }
	doc, first, second, sys := transfer("first.txt"), transfer("two.txt"), transfer("three.txt"), transfer("sys.txt")
	payload := object{"files": object{"doc": doc, "pages": []any{first, second}}, "attachments": []any{sys}}
	verify(d.stream(resource, "POST", path, payload), "end_user")
}

const openApprovalGraph = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[{"variable":"text","type":"text-input","required":true}]}},
 {"id":"r","data":{"type":"human-input","title":"Review","form_content":"{{#s.text#}} {{#$output.note#}}","delivery_methods":[{"type":"webapp"}],
 "inputs":[{"type":"paragraph","output_variable_name":"note","default":{"type":"variable","selector":["s","text"]}}],
 "user_actions":[{"id":"ok","title":"Approve"}]}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"answer","value_selector":["r","__rendered_content"]}]}},
 {"id":"expired","data":{"type":"end","outputs":[{"variable":"state","value_selector":["r","__action_id"]}]}}
 ],"edges":[{"source":"s","target":"r"},{"source":"r","sourceHandle":"ok","target":"e"},{"source":"r","sourceHandle":"__timeout","target":"expired"}]}`

func (d *deployment) pauseOpen(key, app string) (id, token string) {
	d.T.Helper()
	frames := d.stream(key, "POST", openPrefix+"/apps/"+app+"/workflow:run", object{"inputs": object{"text": "check"}})
	ask := frames[len(frames)-2]
	if ask["event"] != "human_input_required" || frames[len(frames)-1]["event"] != "workflow_paused" {
		d.T.Fatal(frames[len(frames)-1])
	}
	token, _ = ask["data"].(object)["form_token"].(string)
	if token == "" {
		d.T.Fatal("missing token")
	}
	hints, _ := ask["hints"].([]any)
	if len(hints) != 1 {
		d.T.Fatal("missing action hints")
	}
	hint := hints[0].(object)
	payload := hint["input"].(object)
	note, exists := payload["inputs"].(object)["note"]
	if hint["summary"] != "Approve" || hint["op"] != "submit.run.form" || !exists || note != nil || payload["app_id"] != app || payload["action"] != "ok" || payload["form_token"] != token || len(hint["form"].([]any)) != 1 {
		d.T.Fatal("invalid action hint")
	}
	return frames[0]["workflow_run_id"].(string), token
}

func TestOpenWorkflowPause(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(openApprovalGraph)
	_, pat := d.personal(app)
	d.pauseOpen(pat, app)
	d.pauseOpen(d.appResourceKey(app), app)
}

func TestOpenRunControl(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(openApprovalGraph)
	_, pat := d.personal(app)
	read := d.openGrant("openapi:read", d.Tenant)
	resource := d.appResourceKey(app)
	other := d.appResourceKey(app)
	accountRun, token := d.pauseOpen(pat, app)
	visitorRun, _ := d.pauseOpen(resource, app)
	stop()
	d.start("api")
	base := openPrefix + "/apps/" + app + "/runs/"
	events := base + accountRun + "/events"
	d.json(read, "GET", events, nil, 403)
	d.json(resource, "GET", base+visitorRun+"/events", nil, 403)
	if res := d.json(pat, "GET", base+visitorRun+"/events", nil, 404); res["code"] != "not_found" {
		t.Fatal(res)
	}
	if res := d.json(pat, "GET", base+"bad/events", nil, 404); res["code"] != "run_not_found" {
		t.Fatal(res)
	}
	if res := d.json(pat, "GET", events+"?continue_on_pause=wrong", nil, 422); res["code"] != "invalid_param" {
		t.Fatal(res)
	}
	frames := d.stream(pat, "GET", events+"?include_state_snapshot=y&continue_on_pause=0", nil)
	ask := frames[len(frames)-2]
	if frames[0]["event"] != "workflow_started" || ask["event"] != "human_input_required" || frames[len(frames)-1]["event"] != "workflow_paused" || ask["data"].(object)["form_token"] != token || ask["hints"] == nil {
		t.Fatal("missing restored pause state")
	}
	for _, tc := range []struct{ key, id string }{{pat, visitorRun}, {resource, accountRun}, {other, visitorRun}, {pat, "bad"}, {pat, uuid.NewString()}} {
		if res := d.json(tc.key, "POST", base+tc.id+":stop", object{}, 404); res["code"] != "run_not_found" {
			t.Fatal(res)
		}
	}
	for _, tc := range []struct{ key, id string }{{pat, accountRun}, {resource, visitorRun}} {
		url := base + tc.id + ":stop"
		if res := d.json(tc.key, "POST", url, object{}, 200); res["result"] != "success" {
			t.Fatal(res)
		}
		d.await("workflow cancelled", func() bool {
			var status string
			return db.QueryRow(t.Context(), "SELECT status FROM workflow_runs WHERE id=$1", tc.id).Scan(&status) == nil && status == "stopped"
		})
		if res := d.json(tc.key, "POST", url, object{}, 409); res["code"] != "run_not_stoppable" {
			t.Fatal(res)
		}
	}
	terminal := d.stream(pat, "GET", events, nil)
	if len(terminal) != 1 || terminal[0]["event"] != "workflow_finished" || terminal[0]["task_id"] != accountRun || terminal[0]["data"].(object)["status"] != "stopped" {
		t.Fatal(terminal)
	}
}

func TestOpenFormResume(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	app, _ := d.publish(openApprovalGraph)
	other, _ := d.publish(openApprovalGraph)
	_, pat := d.personal("")
	read := d.openGrant("openapi:read", d.Tenant)
	resource := d.appResourceKey(app)
	id, token := d.pauseOpen(pat, app)
	stop()
	d.start("api")
	base := openPrefix + "/apps/" + app
	path := base + "/human-input-forms/" + token
	submit := path + ":submit"
	d.json(read, "GET", path, nil, 403)
	d.json(resource, "GET", path, nil, 403)
	d.json(resource, "POST", submit, object{}, 403)
	if res := d.json(pat, "GET", openPrefix+"/apps/"+other+"/human-input-forms/"+token, nil, 404); res["code"] != "form_not_found" {
		t.Fatal(res)
	}
	definition := d.json(pat, "GET", path, nil, 200)
	if definition["form_content"] != "check {{#$output.note#}}" || definition["resolved_default_values"].(object)["note"] != "check" || definition["user_actions"].([]any)[0].(object)["id"] != "ok" {
		t.Fatal(definition)
	}
	if res := d.json(pat, "POST", submit, object{}, 422); len(res["details"].([]any)) != 2 {
		t.Fatal(res)
	}
	invalid := object{"action": "nope", "inputs": object{"note": "answer"}}
	if res := d.json(pat, "POST", submit, invalid, 400); res["code"] != "invalid_form_data" {
		t.Fatal(res)
	}
	events := base + "/runs/" + id + "/events"
	req, err := http.NewRequestWithContext(t.Context(), "GET", d.URL+events+"?include_state_snapshot=true&continue_on_pause=true", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+pat)
	c := &http.Client{Transport: d.Client.Transport, Timeout: d.Client.Timeout}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	answer := object{"action": "ok", "inputs": object{"note": "answer"}}
	accepted := d.json(pat, "POST", submit, answer, 200)
	hint := accepted["hints"].([]any)[0].(object)
	if hint["op"] != "get.run.event" || hint["input"].(object)["run_id"] != id || hint["input"].(object)["include_state_snapshot"] != true {
		t.Fatal(accepted)
	}
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	frames := d.events(raw, res.Header)
	filled := 0
	for _, ev := range frames {
		if ev["event"] == "human_input_form_filled" {
			filled++
		}
	}
	end := frames[len(frames)-1]
	if filled != 1 || end["event"] != "workflow_finished" || end["data"].(object)["outputs"].(object)["answer"] != "check answer" {
		t.Fatal(filled, end)
	}
	if dup := d.json(pat, "POST", submit, answer, 412); dup["code"] != "human_input_form_submitted" {
		t.Fatal(dup)
	}
	d.json(pat, "GET", path, nil, 412)
	var actor string
	if err := db.QueryRow(t.Context(), `SELECT submission_user_id::text FROM human_input_forms WHERE workflow_run_id=$1 AND submission_end_user_id IS NULL AND selected_action_id='ok'`, id).Scan(&actor); err != nil || actor != d.Account {
		t.Fatal(actor, err)
	}
	_, otherToken := d.pauseOpen(pat, app)
	pgtest.Exec(t, db, `UPDATE human_input_form_recipients SET recipient_type='console' WHERE access_token=$1`, otherToken)
	if res := d.json(pat, "GET", base+"/human-input-forms/"+otherToken, nil, 403); res["code"] != "recipient_surface_mismatch" || res["hint"] == nil {
		t.Fatal(res)
	}
	d.json(pat, "POST", base+"/human-input-forms/"+otherToken+":submit", object{}, 403)
}
