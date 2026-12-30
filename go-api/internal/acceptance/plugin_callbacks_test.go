package acceptance_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) plugin(path string, input object, status int) object {
	d.T.Helper()
	raw, _ := d.service("", "POST", "/inner/api/"+path, input, status, map[string]string{"X-Inner-Api-Key": "gateway-key"})
	var got object
	if err := json.Unmarshal(raw, &got); err != nil {
		d.T.Fatal(err)
	}
	return got
}

func TestPluginAppInfo(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	app, _ := d.publish(childGraph)
	input := object{"tenant_id": d.Tenant, "user_id": d.Account, "user_from": "account", "app_id": app}
	const route = "fetch/app/info"
	d.service("", "POST", "/inner/api/"+route, input, 404, map[string]string{"X-Inner-Api-Key": "wrong"})
	count := func(n int) {
		t.Helper()
		var got int
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM end_users WHERE tenant_id=$1", d.Tenant).Scan(&got); err != nil || got != n {
			t.Fatal(got, n, err)
		}
	}
	count(0)
	pgtest.Exec(t, db, "UPDATE apps SET enable_api=false,enable_site=false WHERE id=$1", app)
	for range 2 {
		got := d.plugin(route, input, 200)
		fields := got["data"].(object)["data"].(object)
		form := fields["user_input_form"].([]any)
		if got["error"] != "" || len(form) != 2 || form[0].(object)["text-input"].(object)["variable"] != "left" || fields["system_parameters"] == nil {
			t.Fatal(got)
		}
	}
	count(1)
	var user string
	if err := db.QueryRow(t.Context(), "SELECT id::text FROM end_users WHERE tenant_id=$1 AND type='service-api' AND session_id=$2 AND NOT is_anonymous", d.Tenant, d.Account).Scan(&user); err != nil || user == d.Account {
		t.Fatal(err)
	}
	input["user_id"] = strings.ToUpper(user)
	d.plugin(route, input, 200)
	count(1)
	input["user_id"] = ""
	d.plugin(route, input, 200)
	input["user_id"] = "DEFAULT-USER"
	d.plugin(route, input, 200)
	count(2)
	foreign := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'Other')", foreign)
	input["tenant_id"] = foreign
	input["user_id"] = user
	if got := d.plugin(route, input, 400); got["message"] != "app not found" {
		t.Fatal(got)
	}
	var scoped bool
	if err := db.QueryRow(t.Context(), "SELECT is_anonymous AND session_id='DEFAULT-USER' FROM end_users WHERE tenant_id=$1 AND is_anonymous", d.Tenant).Scan(&scoped); err != nil || !scoped {
		t.Fatal(err)
	}
	if err := db.QueryRow(t.Context(), "SELECT id::text<>$1 FROM end_users WHERE tenant_id=$2 AND session_id=$1", user, foreign).Scan(&scoped); err != nil || !scoped {
		t.Fatal(err)
	}
	input["tenant_id"] = d.Tenant
	input["app_id"] = d.JSON("POST", "apps", object{"name": "Unreleased", "mode": "workflow"}, 201)["id"]
	if got := d.plugin(route, input, 400); got["message"] != "unexpected app type" {
		t.Fatal(got)
	}
	delete(input, "user_id")
	d.plugin(route, input, 400)
	count(2)
}

func (d *deployment) pluginStream(path string, input object) []object {
	d.T.Helper()
	data, h := d.service("", "POST", "/inner/api/"+path, input, 200, map[string]string{"X-Inner-Api-Key": "gateway-key"})
	if !strings.HasPrefix(h.Get("Content-Type"), "text/event-stream") {
		d.T.Fatal(h)
	}
	var events []object
	for len(data) > 0 {
		if len(data) < 14 || !bytes.Equal(data[:4], []byte{15, 0, 10, 0}) || !bytes.Equal(data[8:14], make([]byte, 6)) {
			d.T.Fatal("malformed plugin frame header")
		}
		n := int(binary.LittleEndian.Uint32(data[4:8]))
		if n < 1 || n > len(data)-14 {
			d.T.Fatal("truncated plugin frame")
		}
		var event object
		if err := json.Unmarshal(data[14:14+n], &event); err != nil || event["error"] == nil {
			d.T.Fatal(err, event)
		}
		events = append(events, event)
		data = data[14+n:]
	}
	if len(events) == 0 {
		d.T.Fatal("empty callback stream")
	}
	return events
}

func TestPluginAppInvocation(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.env = append(d.env, "INNER_API_KEY_FOR_PLUGIN=gateway-key")
	d.start("api")
	d.Login()
	d.openModel()
	const route = "invoke/app"
	session := uuid.NewString()
	count := 0
	for _, mode := range []string{"workflow", "advanced-chat", "chat", "agent-chat"} {
		var id string
		if mode == "workflow" {
			id, _ = d.publish(childGraph)
		} else {
			id = d.openChatApp(mode)
		}
		input := object{"app_id": id, "user_id": session, "tenant_id": d.Tenant, "inputs": object{"left": "blue", "right": "amber", "name": "Lee"}, "query": "hello", "response_mode": "blocking"}
		rows := d.pluginStream(route, input)
		if len(rows) != 1 || rows[0]["error"] != "" {
			t.Fatal(mode, rows)
		}
		first := rows[0]["data"].(object)
		if mode == "workflow" {
			result := first["data"].(object)
			if result["status"] != "succeeded" || result["outputs"].(object)["choice"] != "blue" {
				t.Fatal(first)
			}
		} else {
			expected := "hello world"
			if mode == "advanced-chat" {
				expected = "Lee hello (1)"
			}
			if first["answer"] != expected || first["conversation_id"] == nil {
				t.Fatal(first)
			}
			input["conversation_id"] = first["conversation_id"]
		}
		input["response_mode"] = "streaming"
		input["query"] = "next"
		rows = d.pluginStream(route, input)
		var reply strings.Builder
		for _, event := range rows {
			if event["error"] != "" {
				t.Fatal(mode, event)
			}
			frame := event["data"].(object)
			if frame["event"] == "message" || frame["event"] == "agent_message" {
				reply.WriteString(frame["answer"].(string))
			}
		}
		last := rows[len(rows)-1]["data"].(object)
		if mode == "workflow" {
			if last["event"] != "workflow_finished" || last["data"].(object)["outputs"].(object)["choice"] != "blue" {
				t.Fatal(last)
			}
		} else {
			expected := "hello world"
			if mode == "advanced-chat" {
				expected = "Lee next (2)"
			}
			if last["event"] != "message_end" || last["conversation_id"] != input["conversation_id"] || reply.String() != expected {
				t.Fatal(last, reply.String())
			}
		}
		count++
		var matched bool
		err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM end_users WHERE tenant_id=$1 AND app_id IS NULL AND session_id=$2)=1 AND
 (SELECT count(*) FROM end_users e JOIN end_users u ON u.id::text=e.session_id
 WHERE e.tenant_id=$1 AND e.app_id IS NOT NULL AND u.session_id=$2 AND e.type='service-api')=$3`, d.Tenant, session, count).Scan(&matched)
		if err != nil || !matched {
			t.Fatal(err, mode)
		}
		if mode == "advanced-chat" {
			input["user_id"] = "someone-else"
			rejected := d.pluginStream(route, input)
			if len(rejected) != 1 || rejected[0]["data"] != nil || rejected[0]["error"] == "" {
				t.Fatal(rejected)
			}
		}
	}
}
