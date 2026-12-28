package adapter_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func newClient(t *testing.T, f func(http.ResponseWriter, *http.Request, mock.Call)) (*adapter.Client, *mock.Daemon) {
	t.Helper()
	d := mock.New(t, f)
	c, err := adapter.New(d.URL, mock.Key, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, d
}

func dispatch() domain.Dispatch {
	return domain.Dispatch{Tenant: uuid.NewString(), User: uuid.NewString(), App: uuid.NewString(),
		ID: domain.ID{Plugin: "org/test", Name: "provider"}, Identifier: "org/test:1.0.0@digest",
		Credentials: domain.Credentials{"api_key": "sensitive-test-value"}, CredentialType: "api-key"}
}
func model(d domain.Dispatch) domain.LLMRequest {
	return domain.LLMRequest{Model: domain.Model{Dispatch: d, Name: "test-chat", Type: "llm"}, Messages: []domain.Object{{"role": "user", "content": "hi"}}, Parameters: domain.Object{"temperature": 0.2}, Stream: true}
}

func TestPluginDaemonStreaming(t *testing.T) {
	who := dispatch()
	first := make(chan struct{})
	client, daemon := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		data, _ := c.Body["data"].(map[string]any)
		cred, _ := data["credentials"].(map[string]any)
		if c.Method != "POST" || c.Path != "dispatch/llm/invoke" || c.Tenant != who.Tenant || c.Plugin != who.ID.Plugin || c.Identifier != who.Identifier ||
			c.Body["user_id"] != who.User || c.Body["app_id"] != who.App || data["model_type"] != "llm" || data["model"] != "test-chat" || data["provider"] != "provider" || cred["api_key"] != "sensitive-test-value" || data["prompt_messages"] == nil {
			t.Error("incorrect model dispatch contract")
			http.Error(w, "bad request", 400)
			return
		}
		_, _ = io.WriteString(w, ": ping\r\n\r\n")
		mock.Send(w, mock.Delta(0, "答", "", nil))
		if data["stream"] == true {
			select {
			case <-first:
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Second):
				t.Error("buffered first token")
				return
			}
		}
		part := mock.Delta(1, []any{map[string]string{"type": "text", "data": "案"}}, "stop", domain.Object{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6})
		part["structured_output"] = domain.Object{"ok": true}
		mock.Send(w, part)
	})
	var got []string
	reply, err := domain.Complete(t.Context(), client, model(who), func(c domain.Chunk) error {
		got = append(got, c.Text())
		if len(got) == 1 {
			close(first)
		}
		return nil
	})
	if err != nil || strings.Join(got, "/") != "答/案" || reply.Text != "答案" || reply.Usage["total_tokens"] != json.Number("6") || reply.FinishReason != "stop" || reply.Structured["ok"] != true {
		t.Fatal(reply, got, err)
	}
	req := model(who)
	req.Stream = false
	result, err := domain.Complete(t.Context(), client, req, nil)
	if err != nil || result.Text != reply.Text || result.Usage["prompt_tokens"] != json.Number("4") {
		t.Fatal(result, err)
	}
	req.Identifier = "org/unrelated:0.0.1@x"
	if _, err := domain.Complete(t.Context(), client, req, nil); !errors.Is(err, domain.ErrPluginIdentity) || len(daemon.Calls()) != 2 {
		t.Fatal(err)
	}
}

func TestPluginToolAndTrigger(t *testing.T) {
	who := dispatch()
	who.Conversation, who.Message = uuid.NewString(), uuid.NewString()
	raw := []byte("POST /hook?flag=? HTTP/1.1\r\nX-Unit: yes\r\n\r\n{}\x00")
	client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		data := c.Body["data"].(map[string]any)
		switch c.Path {
		case "dispatch/tool/invoke":
			if c.Body["conversation_id"] != who.Conversation || c.Body["message_id"] != who.Message || data["tool"] != "lookup" || data["credential_type"] != "api-key" {
				t.Error("incorrect tool request")
			}
			for i, blob := range []string{"abc", "de"} {
				mock.Send(w, domain.Object{"type": "blob_chunk", "message": domain.Object{"id": "file", "total_length": 5, "sequence": i, "blob": []byte(blob), "end": i == 1}, "meta": domain.Object{"mime_type": "text/plain"}})
				if i == 0 {
					mock.Send(w, domain.Object{"type": "text", "message": domain.Object{"text": "first"}})
				}
			}
		case "dispatch/trigger/dispatch_event":
			if data["raw_http_request"] != hex.EncodeToString(raw) || c.Body["user_id"] != nil {
				t.Error("trigger dispatch lost HTTP request")
			}
			mock.Send(w, domain.Object{"events": []string{"created"}, "payload": domain.Object{"id": 12}, "response": "ok"})
		case "dispatch/trigger/invoke_event":
			if data["event"] != "created" || data["payload"] == nil || c.Body["user_id"] != who.User {
				t.Error("trigger invocation lost payload")
			}
			mock.Send(w, domain.Object{"variables": domain.Object{"valid": true}, "cancelled": false})
		default:
			t.Error(c.Path)
		}
	})
	var list []domain.ToolMessage
	err := client.InvokeTool(t.Context(), domain.ToolRequest{Dispatch: who, Tool: "lookup", Parameters: domain.Object{"q": "search"}}, func(m domain.ToolMessage) error { list = append(list, m); return nil })
	if err != nil || len(list) != 2 || list[0].Message["text"] != "first" || list[1].Type != "blob" || string(list[1].Message["blob"].([]byte)) != "abcde" || list[1].Meta["mime_type"] != "text/plain" {
		t.Fatal(list, err)
	}
	trigger := domain.TriggerRequest{Dispatch: who, Subscription: domain.Object{}, RawHTTP: raw}
	resp, err := client.Trigger(t.Context(), trigger)
	if err != nil || resp["response"] != "ok" {
		t.Fatal(resp, err)
	}
	trigger.Event = "created"
	trigger.Payload = resp["payload"].(map[string]any)
	resp, err = client.Trigger(t.Context(), trigger)
	if err != nil || resp["variables"].(map[string]any)["valid"] != true {
		t.Fatal(resp, err)
	}
}

func TestPluginErrorsAndCancellation(t *testing.T) {
	who := dispatch()
	for _, stream := range []string{"", ": heartbeat\n", "data: {broken", "{}\n", "{\"code\":0,\"data\":null}", `data: {"code":0,"data":{"model":"test-chat"}}`, `data: {"code":-500,"message":"sensitive-test-value"}`} {
		client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) { _, _ = io.WriteString(w, stream) })
		if _, err := domain.Complete(t.Context(), client, model(who), nil); err == nil || strings.Contains(err.Error(), "sensitive-test-value") {
			t.Fatal("expected safe failure", err)
		}
	}
	client, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		mock.Send(w, mock.Delta(0, "partial", "", nil))
		inner, _ := json.Marshal(domain.Object{"error_type": "PluginInvokeError", "message": `{"error_type":"InvokeRateLimitError","message":"sensitive-test-value"}`})
		b, _ := json.Marshal(domain.Object{"code": -500, "message": string(inner)})
		_, _ = fmt.Fprintf(w, "data: %s\n", b)
	})
	reply, err := domain.Complete(t.Context(), client, model(who), nil)
	var pe *domain.PluginError
	if !errors.As(err, &pe) || pe.Kind != "InvokeRateLimitError" || pe.Code != -500 || reply.Text != "" || strings.Contains(err.Error(), "sensitive-test-value") {
		t.Fatal(err)
	}
	for _, cancelParent := range []bool{false, true} {
		stopped := make(chan struct{})
		c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
			defer close(stopped)
			mock.Send(w, mock.Delta(0, "part", "", nil))
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
				t.Error("upstream still active")
			}
		})
		ctx, cancel := context.WithCancel(t.Context())
		expected := errors.New("stop consumer")
		var once sync.Once
		_, err = domain.Complete(ctx, c, model(who), func(domain.Chunk) error {
			if cancelParent {
				once.Do(cancel)
				return nil
			}
			return expected
		})
		cancel()
		if cancelParent {
			expected = context.Canceled
		}
		if !errors.Is(err, expected) {
			t.Fatal(err)
		}
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("did not close upstream")
		}
	}
}

func TestEmbeddingBatchTokenCounts(t *testing.T) {
	who := dispatch()
	m := domain.Model{Dispatch: who, Name: "test-embedding", Type: "text-embedding"}
	counts := make(chan []any, 1)
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		data, _ := call.Body["data"].(map[string]any)
		if call.Path != "dispatch/text_embedding/num_tokens" || call.Tenant != who.Tenant || call.Identifier != who.Identifier || data["model_type"] != m.Type || data["model"] != m.Name || fmt.Sprint(data["texts"]) != "[中文 example]" {
			t.Errorf("bad dispatch: %s", call.Path)
		}
		mock.Send(w, domain.Object{"num_tokens": <-counts})
	})
	for i, reply := range [][]any{{2, 3}, {0}, {3, -1}, {1, nil}, {2, 1.5}, {1, 1 << 31}} {
		counts <- reply
		got, err := c.EmbeddingTokens(t.Context(), m, []string{"中文", "example"})
		if i == 0 {
			if err != nil || fmt.Sprint(got) != "[2 3]" {
				t.Fatal(got, err)
			}
		} else if !errors.Is(err, domain.ErrProtocol) {
			t.Fatal(reply, got, err)
		}
	}
}

func TestEmbeddingFileDispatch(t *testing.T) {
	m := domain.Model{Dispatch: dispatch(), Name: "test-image", Type: "text-embedding"}
	c, _ := newClient(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		data, _ := call.Body["data"].(domain.Object)
		if call.Path != "dispatch/multimodal_embedding/invoke" || call.Tenant != m.Tenant || call.Identifier != m.Identifier || data["model"] != m.Name || data["model_type"] != m.Type || data["input_type"] != "document" || fmt.Sprint(data["documents"]) != "[map[content:YQ== content_type:image file_id:f]]" {
			t.Errorf("bad file embedding dispatch %s", call.Path)
		}
		mock.Send(w, domain.Object{"embeddings": [][]float64{{0.5, 0.5}}})
	})
	got, err := c.EmbedFiles(t.Context(), m, []domain.Object{{"content": "YQ==", "content_type": "image", "file_id": "f"}}, "document")
	if err != nil || fmt.Sprint(got["embeddings"]) != "[[0.5 0.5]]" {
		t.Fatal(got, err)
	}
}
func TestLanguageTokenCounts(t *testing.T) {
	who := dispatch()
	m := domain.Model{Dispatch: who, Name: "test-chat", Type: "llm"}
	counts := make(chan any, 1)
	c, _ := newClient(t, func(w http.ResponseWriter, _ *http.Request, call mock.Call) {
		data := call.Body["data"].(domain.Object)
		if call.Path != "dispatch/llm/num_tokens" || call.Tenant != who.Tenant || call.Identifier != who.Identifier || data["model_type"] != "llm" || data["model"] != "test-chat" || len(data["prompt_messages"].([]any)) != 1 || len(data["tools"].([]any)) != 1 {
			t.Error("bad token request", call.Path)
		}
		mock.Send(w, domain.Object{"num_tokens": <-counts})
	})
	for i, v := range []any{8, -1, nil, 1.5, 1 << 31} {
		counts <- v
		got, err := c.LLMTokens(t.Context(), m, []domain.Object{{"role": "user", "content": "你好"}}, []domain.Object{{"name": "lookup"}})
		if i == 0 {
			if err != nil || got != 8 {
				t.Fatal(got, err)
			}
		} else if !errors.Is(err, domain.ErrProtocol) {
			t.Fatal(v, got, err)
		}
	}
}
