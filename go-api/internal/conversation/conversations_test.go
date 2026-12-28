package conversation_test

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const conversations = "/v1/conversations"

func TestOwnedConversations(t *testing.T) {
	h := newHost(t, greeting)
	var ids []string
	for _, q := range []string{"一", "二", "三"} {
		b := chatBody()
		b["query"] = q
		ids = append(ids, h.json("POST", chatPath, b, 200)["conversation_id"].(string))
	}
	h.exec("UPDATE conversations SET created_at=date_trunc('hour',now()),updated_at=date_trunc('hour',now())")
	slices.Sort(ids)
	for _, sort := range []string{"created_at", "updated_at", "-created_at", "-updated_at"} {
		path := conversations + "?user=visitor&sort_by=" + sort + "&limit=2"
		page := h.json("GET", path, nil, 200)
		if page["limit"] != float64(2) || page["has_more"] != true || len(page["data"].([]any)) != 2 {
			t.Fatal(page)
		}
		first := page["data"].([]any)
		next := h.json("GET", path+"&last_id="+first[1].(obj)["id"].(string), nil, 200)
		if next["has_more"] != false || len(next["data"].([]any)) != 1 {
			t.Fatal(next)
		}
		all := append(first, next["data"].([]any)...)
		for i, v := range all {
			idx := i
			if strings.HasPrefix(sort, "-") {
				idx = 2 - i
			}
			item := v.(obj)
			if item["id"] != ids[idx] || item["inputs"].(obj)["name"] != "小王" || item["introduction"] != "Hello" || item["status"] != "normal" {
				t.Fatal(item, ids)
			}
		}
	}
	id := ids[0]
	path := conversations + "/" + id
	h.json("GET", conversations+"?user=visitor&limit=101", nil, 422)
	h.json("GET", conversations+"?user=visitor&sort_by=other", nil, 422)
	if data := h.json("GET", conversations+"?user=other", nil, 200)["data"].([]any); len(data) != 0 {
		t.Fatal(data)
	}
	if res := h.json("GET", conversations+"?user=other&last_id="+id, nil, 404); res["code"] != "conversation_cursor_not_found" {
		t.Fatal(res)
	}
	h.json("POST", path+"/name", obj{"user": "visitor", "name": " "}, 422)
	h.json("POST", path+"/name", obj{"user": "other", "name": "改名"}, 404)
	if row := h.json("POST", path+"/name", obj{"user": "visitor", "name": "人工命名"}, 200); row["name"] != "人工命名" || row["id"] != id {
		t.Fatal(row)
	}
	// With no usable default LLM the previous name survives.
	if row := h.json("POST", path+"/name", obj{"user": "visitor", "auto_generate": true}, 200); row["name"] != "人工命名" {
		t.Fatal(row)
	}
	h.json("DELETE", path, obj{"user": "other"}, 404)
	binding, workspace := uuid.NewString(), uuid.NewString()
	h.exec("UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2", binding, id)
	h.json("DELETE", path, obj{"user": "visitor"}, 409)
	h.exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref) VALUES($1,$2,$3,'conversation',$4,'session','w')`, workspace, h.req.Tenant, h.req.App, id)
	h.exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref) VALUES($1,$2,$3,$4,$5,$6,'snapshot','b')`, binding, h.req.Tenant, h.req.App, workspace, uuid.NewString(), uuid.NewString())
	h.json("DELETE", path, obj{"user": "visitor"}, 204)
	var ok bool
	err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT b.status='retired' AND w.status='retired' AND w.active_guard IS NULL AND c.is_deleted
 FROM agent_workspace_bindings b JOIN agent_workspaces w ON b.workspace_id=w.id JOIN conversations c ON w.owner_id=c.id WHERE b.id=$1`, binding).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	h.json("DELETE", path, obj{"user": "visitor"}, 404)
	h.json("POST", path+"/name", obj{"user": "visitor", "name": "不可恢复"}, 404)
	if n := len(h.json("GET", conversations+"?user=visitor", nil, 200)["data"].([]any)); n != 2 || h.count("messages") != 3 {
		t.Fatal(n)
	}
}

func (h *host) credentials() {
	h.t.Helper()
	h.c.JSON("POST", "workspaces/current/model-providers/"+mock.Provider+"/credentials", obj{"credentials": obj{"api_key": "fixture-test-key", "endpoint": "test"}}, 201)
}

func TestAutoNaming(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "dispatch/llm/invoke" {
			return false
		}
		data := c.Body["data"].(obj)
		if data["stream"] != false || !strings.HasSuffix(data["prompt_messages"].([]any)[0].(obj)["content"].(string), "你好\n") {
			t.Error("title input", data["prompt_messages"])
		}
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				t.Error("model call blocked rename")
			}
		}
		mock.Send(w, mock.Delta(0, `{"Your Output":"问候语"}`, "stop", nil))
		return true
	})
	h.credentials()
	b := chatBody()
	id := h.json("POST", chatPath, b, 200)["conversation_id"].(string)
	done := make(chan string, 1)
	go func() {
		row, err := h.s.Rename(t.Context(), h.req.Caller, id, "", true)
		if err != nil {
			t.Error(err)
		}
		done <- row.Name
	}()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("missing title invocation")
	}
	path := conversations + "/" + id + "/name"
	h.json("POST", path, obj{"user": "visitor", "name": "自定义"}, 200)
	close(release)
	if name := <-done; name != "自定义" {
		t.Fatal(name)
	}
	if name := h.json("GET", conversations+"?user=visitor", nil, 200)["data"].([]any)[0].(obj)["name"]; name != "自定义" {
		t.Fatal(name)
	}
	row := h.json("POST", path, obj{"user": "visitor", "auto_generate": true}, 200)
	if row["name"] != "问候语" || calls.Load() != 2 {
		t.Fatal(row, calls.Load())
	}
	b["auto_generate_name"] = true
	other := h.json("POST", chatPath, b, 200)["conversation_id"].(string)
	deadline := time.Now().Add(4 * time.Second)
	for {
		c, err := h.s.Store.Conversation(t.Context(), h.req.Caller, other)
		if err != nil {
			t.Fatal(err)
		}
		if c.Name == "问候语" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(c.Name, calls.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestConcurrentMessageFeedback(t *testing.T) {
	h := newHost(t, greeting)
	first := h.json("POST", chatPath, chatBody(), 200)
	id := first["id"].(string)
	path := "/v1/messages/" + id + "/feedbacks"
	feedbacks := "/v1/app/feedbacks"
	if row := h.json("POST", path, obj{"user": "visitor", "rating": nil}, 400); row["code"] != "message_feedback_rating_required" {
		t.Fatal(row)
	}
	h.json("POST", path, obj{"user": "other", "rating": "like"}, 404)
	h.json("POST", path, obj{"user": "visitor", "rating": "other"}, 422)
	rating := "like"
	jobs := make(chan error, 16)
	for range cap(jobs) {
		go func() { jobs <- h.s.Store.Feedback(t.Context(), h.req.Caller, id, &rating, nil) }()
	}
	for range cap(jobs) {
		if err := <-jobs; err != nil {
			t.Fatal(err)
		}
	}
	if h.count("message_feedbacks") != 1 {
		t.Fatal("racing feedback created duplicates")
	}
	item := h.json("GET", feedbacks, nil, 200)["data"].([]any)[0].(obj)
	if item["rating"] != "like" || item["content"] != nil || item["from_end_user_id"] != h.req.User || item["conversation_id"] != first["conversation_id"] || item["from_source"] != "user" || item["from_account_id"] != nil {
		t.Fatal(item)
	}
	h.json("POST", path, obj{"user": "visitor", "rating": "dislike", "content": "缺少来源"}, 200)
	if next := h.json("GET", feedbacks+"?limit=1", nil, 200)["data"].([]any)[0].(obj); next["id"] != item["id"] || next["content"] != "缺少来源" || next["rating"] != "dislike" {
		t.Fatal(next)
	}
	if data := h.json("GET", feedbacks+"?page=2&limit=1", nil, 200)["data"].([]any); len(data) != 0 {
		t.Fatal(data)
	}
	h.json("POST", path, obj{"user": "other", "rating": nil}, 404)
	h.json("POST", path, obj{"user": "visitor", "rating": nil}, 200)
	if h.count("message_feedbacks") != 0 {
		t.Fatal("feedback not revoked")
	}
	h.json("DELETE", conversations+"/"+first["conversation_id"].(string), obj{"user": "visitor"}, 204)
	h.json("POST", path, obj{"user": "visitor", "rating": "like"}, 404)
}
