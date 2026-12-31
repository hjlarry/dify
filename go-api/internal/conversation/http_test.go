package conversation_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (h *host) request(method, path string, payload any, want int) *http.Response {
	h.t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			h.t.Fatal(err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(h.t.Context(), method, h.c.URL+path, body)
	if err != nil {
		h.t.Fatal(err)
	}
	if strings.HasPrefix(path, "/api/") {
		req.Header.Set("X-App-Code", "web-code")
		if h.passport != "" {
			req.Header.Set("X-App-Passport", h.passport)
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+h.key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.c.Client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	if resp.StatusCode != want {
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		h.t.Fatalf("%s %s: want %d got %d %s", method, path, want, resp.StatusCode, data)
	}
	return resp
}

func (h *host) json(method, path string, payload any, want int) obj {
	h.t.Helper()
	resp := h.request(method, path, payload, want)
	defer func() { _ = resp.Body.Close() }()
	if want == 204 {
		return nil
	}
	var body obj
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		h.t.Fatal(err)
	}
	return body
}

func frames(t *testing.T, b []byte) []obj {
	t.Helper()
	var events []obj
	for _, line := range strings.Split(string(b), "\n") {
		raw, found := strings.CutPrefix(line, "data: ")
		if !found {
			continue
		}
		var item obj
		if err := json.Unmarshal([]byte(raw), &item); err != nil {
			t.Fatal(line, err)
		}
		events = append(events, item)
	}
	if len(events) == 0 {
		t.Fatalf("empty stream: %.400s", b)
	}
	return events
}

func (h *host) stream(path string, payload any) []obj {
	h.t.Helper()
	resp := h.request("POST", path, payload, 200)
	defer func() { _ = resp.Body.Close() }()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || resp.Header.Get("X-Accel-Buffering") != "no" {
		h.t.Fatal(resp.Header)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return frames(h.t, b)
}

func (h *host) draft(graph string) string {
	h.t.Helper()
	id := uuid.NewString()
	h.exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'chat','draft',$5,'{}',now())`, id, h.c.Tenant, h.req.App, h.c.Account, graph)
	return id
}

func chatBody() obj {
	return obj{"user": "visitor", "inputs": obj{"name": "小王"}, "query": "你好", "auto_generate_name": false}
}

const chatPath = "/v1/chat-messages"

func TestChatflowHTTP(t *testing.T) {
	h := newHost(t, greeting)
	body := chatBody()
	h.json("POST", chatPath, obj{"user": "visitor"}, 422)
	body["response_mode"] = "wrong"
	h.json("POST", chatPath, body, 422)
	delete(body, "response_mode")
	first := h.json("POST", chatPath, body, 200)
	if first["event"] != "message" || first["mode"] != "advanced-chat" || first["answer"] != "小王，你好（1）" || first["id"] != first["message_id"] || first["metadata"].(obj)["usage"] == nil || first["workflow_run_id"] != nil {
		t.Fatal(first)
	}
	for _, key := range []string{"message_id", "conversation_id", "task_id"} {
		if uuid.Validate(first[key].(string)) != nil {
			t.Fatal(key, first)
		}
	}
	body["conversation_id"] = first["conversation_id"]
	body["user"] = "different"
	h.json("POST", chatPath, body, 404)
	body["user"] = "visitor"
	body["response_mode"] = "streaming"
	body["trace_session_id"] = "session-2"
	body["query"] = "再见"
	f := h.stream(chatPath, body)
	var kinds []string
	var reply strings.Builder
	for _, event := range f {
		if event["conversation_id"] != first["conversation_id"] || event["message_id"] == first["message_id"] || event["message_id"] != f[0]["message_id"] || event["created_at"] != f[0]["created_at"] || event["task_id"] != f[0]["task_id"] {
			t.Fatal(event)
		}
		kind := event["event"].(string)
		if kind == "message" {
			if event["id"] != event["message_id"] || event["workflow_run_id"] != nil || event["from_variable_selector"] == nil {
				t.Fatal(event)
			}
			reply.WriteString(event["answer"].(string))
		}
		if kind != "message" || len(kinds) == 0 || kinds[len(kinds)-1] != "message" {
			kinds = append(kinds, kind)
		}
	}
	// All answer variables are available at bootstrap. Graphon flushes this
	// complete prefix before the first node_started notification.
	if !slices.Equal(kinds, []string{"workflow_started", "message", "node_started", "node_finished", "node_started", "node_finished", "workflow_finished", "message_end"}) || reply.String() != "小王，再见（2）" {
		t.Fatal(kinds, reply.String())
	}
	if last := f[len(f)-1]; last["id"] != last["message_id"] || last["metadata"].(obj)["usage"] == nil || len(last["files"].([]any)) != 0 {
		t.Fatal(last)
	}
	if h.count("messages") != 2 || h.count("conversations") != 1 {
		t.Fatal("unexpected conversation count")
	}
	draft := h.draft(strings.Replace(greeting, "，", "草稿，", 1))
	body["workflow_id"] = draft
	h.json("POST", chatPath, body, 400)
	body["workflow_id"] = uuid.NewString()
	h.json("POST", chatPath, body, 404)
	body["workflow_id"] = h.version
	h.s.Workflows.Admission.Cloud = true
	h.s.Workflows.Admission.SaaS = h.c.Auth.SaaS
	h.json("POST", chatPath, body, 403)
	h.s.Workflows.Admission.Cloud = false
	delete(body, "conversation_id")
	body["response_mode"] = "blocking"
	if got := h.json("POST", chatPath, body, 200); got["answer"] != "小王，再见（1）" {
		t.Fatal(got)
	}
	raw, _ := json.Marshal(body)
	draftFrames := frames(t, h.c.Do("POST", "/console/api/apps/"+h.req.App+"/advanced-chat/workflows/draft/run", "application/json", bytes.NewReader(raw), 200))
	var full string
	for _, v := range draftFrames {
		if v["event"] == "message" {
			full += v["answer"].(string)
		}
	}
	if full != "小王草稿，再见（1）" || draftFrames[len(draftFrames)-1]["event"] != "message_end" {
		t.Fatal(full, draftFrames)
	}
}

func TestChatflowBlockingPauseAndStreamSnapshot(t *testing.T) {
	h := newHost(t, approval)
	b := chatBody()
	b["inputs"] = obj{}
	paused := h.json("POST", chatPath, b, 200)
	if paused["event"] != "workflow_paused" || paused["answer"] != "前：你好。" || paused["data"].(obj)["message_id"] != paused["message_id"] {
		t.Fatal(paused)
	}
	ctx := t.Context()
	id := paused["workflow_run_id"].(string)
	sub := execution.Subscription{Reader: h.s.Workflows.Runs, Principal: h.req.Principal, Origin: "service-api", ID: id}
	state, initial, err := sub.Snapshot(ctx, true)
	if err != nil || state.Chat == nil {
		t.Fatal(err)
	}
	sub.Chat = state.Chat
	var events []obj
	err = sub.Follow(ctx, state.Cursor, initial, func(v run.StreamEvent) error {
		if v.Kind == "ping" {
			return nil
		}
		var data obj
		if err := json.Unmarshal(v.Body, &data); err != nil {
			return err
		}
		if data["message_id"] != paused["id"] || data["conversation_id"] != paused["conversation_id"] {
			t.Fatal(data)
		}
		events = append(events, data)
		return nil
	})
	if err != nil || len(events) < 4 || events[1]["event"] != "message_replace" || events[1]["answer"] != paused["answer"] || events[len(events)-1]["event"] != "workflow_paused" {
		t.Fatal(events, err)
	}
	path := chatPath + "/" + paused["task_id"].(string) + "/stop"
	h.json("POST", path, obj{"user": "different"}, 200)
	if row, err := h.s.Workflows.Runs.Get(ctx, h.req.Principal, id); err != nil || row.Status != "paused" {
		t.Fatal(row.Status, err)
	}
	h.json("POST", path, obj{"user": "visitor"}, 200)
	var last obj
	if err = sub.Follow(ctx, state.Cursor, nil, func(v run.StreamEvent) error {
		if v.Kind == "workflow_finished" {
			return json.Unmarshal(v.Body, &last)
		}
		return nil
	}); err != nil || last["data"].(obj)["status"] != "stopped" {
		t.Fatal(last, err)
	}
}
