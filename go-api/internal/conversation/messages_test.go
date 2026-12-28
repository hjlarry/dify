package conversation_test

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestChatflowConversationLifecycle(t *testing.T) {
	h := newHost(t, greeting)
	b := chatBody()
	first := h.json("POST", chatPath, b, 200)
	id := first["conversation_id"].(string)
	b["conversation_id"] = id
	b["query"] = "下一句"
	b["response_mode"] = "streaming"
	events := h.stream(chatPath, b)
	second := events[0]["message_id"].(string)
	b["query"] = "结束"
	b["response_mode"] = "blocking"
	third := h.json("POST", chatPath, b, 200)
	path := "/v1/messages?user=visitor&conversation_id=" + id
	h.json("GET", "/v1/messages?user=visitor", nil, 422)
	h.json("GET", path+"&limit=0", nil, 422)
	h.json("GET", path+"&first_id="+uuid.NewString(), nil, 404)
	h.json("GET", strings.Replace(path, "visitor", "other", 1), nil, 404)
	h.json("POST", "/v1/messages/"+second+"/feedbacks", obj{"user": "visitor", "rating": "like", "content": "ok"}, 200)
	page := h.json("GET", path+"&limit=2", nil, 200)
	rows := page["data"].([]any)
	if len(rows) != 2 || page["has_more"] != true || rows[0].(obj)["id"] != second || rows[1].(obj)["id"] != third["id"] {
		t.Fatal(page)
	}
	m := rows[0].(obj)
	if m["query"] != "下一句" || m["answer"] != "小王，下一句（2）" || m["parent_message_id"] != uuid.Nil.String() || m["feedback"].(obj)["rating"] != "like" || m["status"] != "normal" || m["metadata"] != nil || m["total_tokens"] != float64(0) || m["inputs"].(obj)["name"] != "小王" {
		t.Fatal(m)
	}
	for _, key := range []string{"agent_thoughts", "message_files", "extra_contents", "retriever_resources"} {
		if len(m[key].([]any)) != 0 {
			t.Fatal(m)
		}
	}
	older := h.json("GET", path+"&limit=2&first_id="+second, nil, 200)
	if older["has_more"] != false || len(older["data"].([]any)) != 1 || older["data"].([]any)[0].(obj)["id"] != first["id"] {
		t.Fatal(older)
	}
	h.json("POST", conversations+"/"+id+"/name", obj{"user": "visitor", "name": "新标题"}, 200)
	h.json("DELETE", conversations+"/"+id, obj{"user": "visitor"}, 204)
	h.json("GET", path, nil, 404)
	h.json("POST", chatPath, b, 404)
	if h.count("messages") != 3 || h.count("workflow_runs") != 3 || h.count("conversations") != 1 {
		t.Fatal("deleted history was modified")
	}
}

func TestOldMessageFilesAndThoughts(t *testing.T) {
	h := newHost(t, greeting)
	c := h.req
	first := h.json("POST", chatPath, chatBody(), 200)
	id, mid := first["conversation_id"].(string), first["id"].(string)
	file := uuid.NewString()
	h.exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,mime_type,created_by_role,created_by) VALUES($1,$2,'local','example','示例.png',10,'png','image/png','end_user',$3)`, file, c.Tenant, c.User)
	h.exec(`INSERT INTO message_files(message_id,type,transfer_method,upload_file_id,created_by_role,created_by,belongs_to) VALUES($1,'image','local_file',$2,'end_user',$3,'user')`, mid, file, c.User)
	fs := h.s.Workflows.Knowledge.Files
	old, err := fs.Preview.URI("image", file, false, time.Now().Add(-100*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(obj{"image": obj{"dify_model_identity": "__dify__file__", "reference": file, "transfer_method": "local_file", "type": "image", "url": old}})
	h.exec(`UPDATE messages SET inputs=$2::json,answer=$3,message_metadata='{"retriever_resources":[{"position":1,"content":"原文"}]}' WHERE id=$1`, mid, raw, "![image]("+old+")")
	h.exec("UPDATE conversations SET inputs=$2::json WHERE id=$1", id, raw)
	for i, meta := range []string{`{"config":{"api_key":"must-not-leak"}}`, `{"agent_v2_tool_activity":{"run_id":"r","tool_call_id":"t","id":"r:t","tool_name":"lookup","status":"succeeded","provider":"must-not-leak"}}`, `{"agent_v2_tool_activity":{"run_id":"r","tool_call_id":"t","id":"r:t","tool_name":"lookup","status":"succeeded","call_limit":{"tool_identity":"tool","limit":2,"used":1,"execution_status":"executed"}}}`} {
		h.exec(`INSERT INTO message_agent_thoughts(message_id,position,thought,tool,tool_input,observation,tool_labels_str,tool_meta_str,created_by_role,created_by) VALUES($1,$2,'do','lookup','{}','result','{"lookup":"查找"}',$3,'end_user',$4)`, mid, i+1, meta, c.User)
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+id, nil, 200)
	data := page["data"].([]any)[0].(obj)
	encoded, _ := json.Marshal(page)
	if strings.Contains(string(encoded), "must-not-leak") || strings.Contains(string(encoded), old) {
		t.Fatal("leaked configuration or expired URL")
	}
	if data["retriever_resources"].([]any)[0].(obj)["content"] != "原文" {
		t.Fatal(data)
	}
	files := data["message_files"].([]any)
	if len(files) != 1 || files[0].(obj)["filename"] != "示例.png" || files[0].(obj)["upload_file_id"] != file {
		t.Fatal(files)
	}
	m := h.json("GET", conversations+"?user=visitor", nil, 200)["data"].([]any)[0].(obj)
	for _, v := range []any{data["inputs"].(obj)["image"].(obj)["url"], m["inputs"].(obj)["image"].(obj)["url"], files[0].(obj)["url"]} {
		link, ok := v.(string)
		if !ok || link == old {
			t.Fatal(v)
		}
		u, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if !fs.Preview.Verify("image", file, q.Get("timestamp"), q.Get("nonce"), q.Get("sign"), time.Now()) {
			t.Fatal("invalid restored link")
		}
	}
	if a := data["answer"].(string); !strings.Contains(a, "file-preview") || strings.Contains(a, "image-preview") {
		t.Fatal(a)
	}
	thoughts := data["agent_thoughts"].([]any)
	if len(thoughts) != 3 || thoughts[0].(obj)["tool_activity"] != nil || thoughts[1].(obj)["tool_activity"] != nil || thoughts[2].(obj)["tool_activity"].(obj)["status"] != "succeeded" || thoughts[0].(obj)["tool_labels"].(obj)["lookup"] != "查找" {
		t.Fatal(thoughts)
	}
}
func TestConversationVariables(t *testing.T) {
	h := newHost(t, strings.Replace(greeting, "{{#sys.query#}}", "{{#conversation.item_limit#}}", 1))
	const id = "00000000-1111-4111-9111-000000000001"
	const second = "00000000-1111-4111-9111-000000000002"
	h.exec("UPDATE workflows SET conversation_variables=$1 WHERE id=$2", `{"item_limit":{"id":"`+id+`","name":"item_limit","value_type":"number","value":3,"description":"上限"},"itemXlimit":{"id":"`+second+`","name":"itemXlimit","value_type":"array[string]","value":["一","二"]}}`, h.version)
	body := chatBody()
	first := h.json("POST", chatPath, body, 200)
	if first["answer"] != "小王，3（1）" {
		t.Fatal(first)
	}
	conv := first["conversation_id"].(string)
	path := "/v1/conversations/" + conv + "/variables"
	query := path + "?user=visitor"
	page := h.json("GET", query+"&limit=1", nil, 200)
	v := page["data"].([]any)[0].(obj)
	if page["has_more"] != true || v["value_type"] != "number" || v["id"] != id || v["value"] != "3" {
		t.Fatal(page)
	}
	next := h.json("GET", query+"&last_id="+id, nil, 200)
	if next["has_more"] != false || next["data"].([]any)[0].(obj)["value"] != "['一', '二']" {
		t.Fatal(next)
	}
	filter := query + "&variable_name=ITEM_l"
	if p := h.json("GET", filter, nil, 200); len(p["data"].([]any)) != 1 {
		t.Fatal(p)
	}
	h.json("GET", filter+"&last_id="+second, nil, 404)
	h.json("GET", query+"&variable_name=--", nil, 422)
	h.json("GET", path+"?user=other", nil, 404)
	put := path + "/" + id
	h.json("PUT", put, obj{"user": "other", "value": 89}, 404)
	h.json("PUT", put, obj{"user": "visitor"}, 422)
	if bad := h.json("PUT", put, obj{"user": "visitor", "value": "9"}, 400); bad["code"] != "conversation_variable_type_mismatch" {
		t.Fatal(bad)
	}
	if v = h.json("GET", filter, nil, 200)["data"].([]any)[0].(obj); v["value"] != "3" {
		t.Fatal(v)
	}
	v = h.json("PUT", put, obj{"user": "visitor", "value": 9}, 200)
	if v["value"] != "9" || v["description"] != "上限" || v["value_type"] != "number" {
		t.Fatal(v)
	}
	body["conversation_id"] = conv
	if r := h.json("POST", chatPath, body, 200); r["answer"] != "小王，9（2）" {
		t.Fatal(r)
	}
	if other := h.json("POST", chatPath, chatBody(), 200); other["answer"] != first["answer"] {
		t.Fatal(other)
	}
}
