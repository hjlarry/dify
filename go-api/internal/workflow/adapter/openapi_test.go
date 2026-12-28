package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type toolTransport func(*http.Request) (*http.Response, error)

func (f toolTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenAPIOperation(t *testing.T) {
	const op = `{"operation_id":"update","method":"PATCH","server_url":"https://example.test/items/{id}?preset=value","parameters":[{"name":"id","type":"string","required":true}],"openapi":{
	"parameters":[{"name":"id","in":"path","required":true},{"name":"q","in":"query"},{"name":"X-Test","in":"header"},{"name":"marker","in":"cookie"}],
	"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Item"}},"multipart/form-data":{"schema":{}}}},
	"components":{"schemas":{"Item":{"required":["number"],"properties":{"number":{"type":"number"},"n":{"type":"number"},"label":{"type":"string","default":"default"},"obj":{"type":"object"},"selected":{"anyOf":[{"type":"integer"},{"type":"boolean"}]},"omitted":{"type":"string"}}}}}}}`
	var c apiCall
	if err := json.Unmarshal([]byte(op), &c.op); err != nil {
		t.Fatal(err)
	}
	c.auth = provider.Credentials{"auth_type": "api_key", "api_key_header_prefix": "bearer", "api_key_value": "demo"}
	stored := "[" + op + "]"
	binding, err := apiBinding(stored, "update", c.auth, nil)
	if err != nil || binding.Parameters["id"].Type != "string" || !binding.Parameters["id"].Required {
		t.Fatal(err, binding.Parameters)
	}
	if _, err := apiBinding(stored, "other", c.auth, nil); !errors.Is(err, provider.ErrMissing) {
		t.Fatal(err)
	}
	args := engine.Fields{"id": "with /?&", "q": "词", "X-Test": "test", "marker": "value", "number": "9007199254740993", "n": "1e-2", "obj": `{"sub":2}`, "selected": "false"}
	const result = `{"answer":"ok"}`
	client := &http.Client{Transport: toolTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "PATCH" || r.URL.EscapedPath() != "/items/with%20%2F%3F%26" || r.URL.Query().Get("q") != "词" || r.URL.Query().Get("preset") != "value" || r.Header.Get("Cookie") != "marker=value" || r.Header.Get("X-Test") != "test" || r.Header.Get("Authorization") != "Bearer demo" || r.Header.Get("Content-Type") != "application/json" {
			t.Error(r.URL, r.Header)
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || string(data) != `{"label":"default","n":0.01,"number":9007199254740993,"obj":{"sub":2},"selected":false}` {
			t.Error(string(data), err)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	var messages []provider.ToolMessage
	err = c.invoke(t.Context(), client, args, func(m provider.ToolMessage) error { messages = append(messages, m); return nil })
	if err != nil || len(messages) != 2 || messages[0].Message["json_object"].(engine.Fields)["answer"] != "ok" || messages[1].Message["text"] != result {
		t.Fatal(err, messages)
	}
	c.auth = provider.Credentials{"auth_type": "api_key_query", "api_key_query_param": "q", "api_key_value": "secret"}
	req, err := c.request(t.Context(), args)
	if err != nil || req.URL.Query().Get("q") != "secret" {
		t.Fatal("bad query authentication", err)
	}
	args["X-Test"] = "bad\r\nvalue"
	if _, err := c.request(t.Context(), args); err == nil {
		t.Fatal("invalid header")
	}
	delete(args, "X-Test")
	delete(args, "number")
	if _, err := c.request(t.Context(), args); err == nil {
		t.Fatal("missing required body parameter")
	}
}

type uploadedFiles struct{}

func (uploadedFiles) Load(_ context.Context, f engine.File, limit int64) ([]byte, error) {
	if f.Reference != "1" && f.Reference != "2" {
		return nil, errors.New("not authorized")
	}
	return []byte("file " + f.Reference), nil
}

func TestOpenAPIFilesAndForms(t *testing.T) {
	for _, media := range []string{"application/x-www-form-urlencoded", "multipart/form-data"} {
		c := apiCall{files: uploadedFiles{}, auth: provider.Credentials{"auth_type": "none"}}
		c.op.URL = "https://example.test/"
		c.op.Method = "POST"
		c.op.OpenAPI.RequestBody.Content = json.RawMessage(`{"` + media + `":{"schema":{"properties":{"tags":{"type":"array"},"files":{"type":"array","items":{"format":"binary","type":"string"}}}}}}`)
		args := engine.Fields{"tags": []any{"a", "b c"}}
		if media == "multipart/form-data" {
			list := []any{}
			for _, id := range []string{"1", "2"} {
				list = append(list, engine.File{Reference: id, TransferMethod: "local_file", Type: "document", Filename: "doc" + id + ".txt", MIMEType: "text/plain"})
			}
			args["files"] = list
		}
		r, err := c.request(t.Context(), args)
		if err != nil {
			t.Fatal(err)
		}
		if media == "multipart/form-data" {
			if err := r.ParseMultipartForm(1024); err != nil {
				t.Fatal(err)
			}
			if len(r.MultipartForm.File["files"]) != 2 || r.MultipartForm.File["files"][1].Filename != "doc2.txt" || len(r.MultipartForm.Value["tags"]) != 2 {
				t.Fatal(r.MultipartForm)
			}
		} else {
			data, _ := io.ReadAll(r.Body)
			if string(data) != "tags=a&tags=b+c" {
				t.Fatal(string(data))
			}
		}
	}
}

func TestOpenAPIProtectedDispatch(t *testing.T) {
	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received.Add(1) }))
	defer server.Close()
	b, err := apiBinding(`[{"operation_id":"call","method":"POST","server_url":"`+server.URL+`/private"}]`, "call", provider.Credentials{"auth_type": "api_key_query", "api_key_value": "sensitive-value"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.Invoke(t.Context(), engine.Fields{}, func(provider.ToolMessage) error { return errors.New("unexpected response") })
	if err == nil || strings.Contains(err.Error(), "sensitive-value") || received.Load() != 0 {
		t.Fatal(err, received.Load())
	}
}
