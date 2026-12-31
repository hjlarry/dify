package acceptance_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const openChatflowGraph = `{"nodes":[
 {"id":"s","data":{"title":"Start","type":"start","variables":[{"variable":"name","label":"Name","type":"text-input","required":true}]}},
 {"id":"a","data":{"title":"Answer","type":"answer","answer":"{{#s.name#}} {{#sys.query#}} ({{#sys.dialogue_count#}})"}}],
 "edges":[{"source":"s","target":"a"}]}`

func (d *deployment) openChatApp(mode string) string {
	d.T.Helper()
	if mode == "advanced-chat" {
		app := d.JSON("POST", "apps", object{"name": "Chatflow", "mode": mode}, 201)["id"].(string)
		d.JSON("POST", "apps/"+app+"/workflows/draft", object{"graph": json.RawMessage(openChatflowGraph), "features": object{}}, 200)
		d.JSON("POST", "apps/"+app+"/workflows/publish", object{}, 200)
		return app
	}
	id, config := uuid.NewString(), uuid.NewString()
	pgtest.Exec(d.T, d.Storage.PG, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,app_model_config_id)
 VALUES($1,$2,'Legacy',$3,true,true,$4)`, id, d.Tenant, mode, config)
	agent := "{}"
	if mode == "agent-chat" {
		agent = `{"enabled":true,"strategy":"function_call","max_iteration":1}`
	}
	pgtest.Exec(d.T, d.Storage.PG, `INSERT INTO app_model_configs(id,app_id,model,opening_statement,pre_prompt,user_input_form,agent_mode)
 VALUES($1,$2,'{"provider":"langgenius/demo/demo","name":"test-chat","mode":"chat","completion_params":{}}','Hi {{name}}','Hello {{name}}','[{"text-input":{"variable":"name","required":true,"max_length":30,"label":"Name"}}]',$3)`, config, id, agent)
	return id
}

func TestOpenChat(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	d.openModel()
	for _, mode := range []string{"chat", "advanced-chat", "agent-chat"} {
		t.Log(mode)
		app := d.openChatApp(mode)
		_, pat := d.personal(app)
		key := d.appResourceKey(app)
		method, op := "chat", "run.console_app.chat"
		if mode == "advanced-chat" {
			method, op = mode, "run.console_app.advanced_chat"
		}
		path := openPrefix + "/apps/" + app + "/" + method + ":run"
		d.json(pat, "POST", path, object{"query": "  "}, 422)
		d.json(key, "POST", path, object{"query": "hi", "conversation_id": "x"}, 422)
		send := func(token, conversation, query, expected string) string {
			t.Helper()
			body := object{"query": query, "auto_generate_name": false, "conversation_id": conversation}
			body["inputs"] = object{"name": "Lee"}
			frames := d.stream(token, "POST", path, body)
			var text strings.Builder
			for _, ev := range frames {
				if ev["event"] == "message" || ev["event"] == "agent_message" {
					text.WriteString(ev["answer"].(string))
				}
			}
			last := frames[len(frames)-1]
			if mode != "advanced-chat" {
				expected = "hello world"
			}
			if last["event"] != "message_end" || text.String() != expected {
				t.Fatal(text.String(), last)
			}
			id := last["conversation_id"].(string)
			if conversation != "" && id != conversation {
				t.Fatal("created another conversation")
			}
			hint := last["hints"].([]any)[0].(object)
			input := hint["input"].(object)
			if hint["op"] != op || input["conversation_id"] != id || input["app_id"] != app || input["query"] != nil || len(input["inputs"].(object)) != 0 {
				t.Fatal(hint)
			}
			var n int
			fromAccount := token == pat
			if err := db.QueryRow(t.Context(), `SELECT count(*) FROM messages m JOIN conversations c ON c.id=m.conversation_id AND c.app_id=m.app_id
 WHERE c.id=$1 AND m.id=$2 AND c.invoke_from='openapi' AND m.invoke_from='openapi' AND c.from_source=m.from_source
 AND (($3::boolean AND c.from_source='console' AND c.from_account_id=$4 AND m.from_account_id=$4 AND c.from_end_user_id IS NULL)
 OR (NOT $3::boolean AND c.from_source='api' AND c.from_end_user_id=m.from_end_user_id AND c.from_account_id IS NULL))`, id, last["message_id"], fromAccount, d.Account).Scan(&n); err != nil || n != 1 {
				t.Fatal("wrong actor", n, err)
			}
			return id
		}
		account := send(pat, "", "  hi ", "Lee hi (1)")
		visitor := send(key, "", "hi", "Lee hi (1)")
		for _, tc := range []struct{ key, id string }{{pat, visitor}, {key, account}, {d.appResourceKey(app), visitor}} {
			if res := d.json(tc.key, "POST", path, object{"query": "peek", "conversation_id": tc.id}, 404); res["message"] != "Conversation Not Exists." {
				t.Fatal(res)
			}
		}
		if res := d.json(pat, "POST", path, object{"query": "again", "conversation_id": account}, 400); res["message"] != "invalid run input" {
			t.Fatal(res)
		}
		send(pat, account, "again", "Lee again (2)")
		send(key, visitor, "again", "Lee again (2)")
	}
}

func TestOpenChatStop(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "dispatch/llm/invoke" {
			mock.Send(w, mock.Delta(0, "first", "", nil))
			select {
			case <-release:
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
				t.Error("model was not cancelled")
			}
			return
		}
		if !mock.Model(w, call) {
			http.NotFound(w, r)
		}
	})
	d := isolated(t, pgtest.Open(t), daemon)
	d.start("api")
	d.Login()
	d.openModel()
	app := d.openChatApp("chat")
	_, pat := d.personal(app)
	key := d.appResourceKey(app)
	base := openPrefix + "/apps/" + app
	req, err := http.NewRequestWithContext(t.Context(), "POST", d.URL+base+"/chat:run", bytes.NewBufferString(`{"query":"hi","inputs":{"name":"Lee"},"auto_generate_name":false}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: d.Client.Transport, Timeout: d.Client.Timeout}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	reader := sse.NewReader(resp.Body, 1<<20)
	first, err := reader.Next()
	var start object
	if err != nil || json.Unmarshal(first.Data, &start) != nil || start["answer"] != "first" {
		t.Fatal(resp.StatusCode, err, start)
	}
	stop := base + "/tasks/" + start["task_id"].(string) + ":stop"
	d.json(pat, "POST", stop, object{}, 404)
	d.json(key, "POST", base+"/tasks/bad:stop", object{}, 404)
	if res := d.json(key, "POST", stop, object{}, 200); res["result"] != "success" {
		t.Fatal(res)
	}
	end, err := reader.Next()
	var last object
	if err != nil || json.Unmarshal(end.Data, &last) != nil || last["event"] != "message_end" || last["hints"] == nil {
		t.Fatal(err, last)
	}
	if _, err = reader.Next(); err != io.EOF {
		t.Fatal(err)
	}
	if res := d.json(key, "POST", stop, object{}, 404); res["message"] != "Task not found" {
		t.Fatal(res)
	}
}
