package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type memoryFiles struct{ stored string }

func (*memoryFiles) Load(_ context.Context, f engine.File, _ int64) ([]byte, error) {
	return []byte("binary-" + f.Reference), nil
}
func (s *memoryFiles) Store(_ context.Context, name, media string, b []byte) (engine.File, error) {
	s.stored = name + " " + media + " " + string(b)
	return engine.File{Type: "document", TransferMethod: "tool_file", Filename: name, Reference: "saved"}, nil
}
func TestHTTPRequestPayloads(t *testing.T) {
	pool := engine.NewPool()
	secret, _ := engine.Typed(engine.Secret, "api-123")
	docs := []engine.File{{Type: "document", TransferMethod: "local_file", Reference: "one", Filename: "first.txt", MIMEType: "text/plain"}, {Type: "document", TransferMethod: "local_file", Reference: "two", Filename: "second.pdf", MIMEType: "application/pdf"}}
	for k, v := range (engine.Fields{"secret": secret, "files": docs, "item": docs[0], "name": "A\"B", "nested": engine.Fields{"n": 42}}) {
		if err := pool.Set(engine.Selector{"s", k}, v); err != nil {
			t.Fatal(err)
		}
	}
	opts := HTTPOptions{Files: &memoryFiles{}, MaxBinarySize: 200}
	for _, tc := range []struct{ kind, data, want string }{
		{"none", `""`, ""},
		{"json", `[{"type":"text","value":"{\"name\":\"{{#s.name#}}\",\"data\":{{#s.nested#}}}"}]`, `{"name":"A\"B","data":{"n":42}}`},
		{"raw-text", `"{{#s.secret#}}"`, "api-123"},
		{"x-www-form-urlencoded", `[{"type":"text","key":"title","value":"{{#s.name#}}"}]`, "title=A%22B"},
		{"binary", `[{"type":"file","file":["s","item"]}]`, "binary-one"},
		{"form-data", `[{"type":"text","key":"k","value":"{{#s.secret#}}"},{"type":"file","key":"files","file":["s","files"]}]`, ""},
	} {
		c := requestConfig{Method: "post", URL: "https://example.test/api", Headers: "X-Key: {{#s.secret#}}\nX-empty:\nCookie: private", Params: "q: {{#s.name#}}\nq: hello\nempty"}
		c.Body.Type, c.Body.Data = tc.kind, []byte(tc.data)
		if err := json.Unmarshal([]byte(`{"type":"api-key","config":{"type":"basic","api_key":"user:pass"}}`), &c.Authorization); err != nil {
			t.Fatal(err)
		}
		req, log, err := c.request(t.Context(), pool, opts)
		if err != nil {
			t.Fatal(tc.kind, err)
		}
		if !slices.Equal(req.URL.Query()["q"], []string{"A\"B", "hello"}) || !req.URL.Query().Has("empty") || req.Header.Get("Authorization") != "Basic dXNlcjpwYXNz" || req.Header.Get("X-Key") != "api-123" {
			t.Fatal(tc.kind, "request mismatch")
		}
		for _, bad := range []string{"private", "api-123", "dXNlcjpwYXNz", "binary-one", "binary-two"} {
			if strings.Contains(log, bad) {
				t.Fatal(tc.kind, "private data in request log")
			}
		}
		content, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if tc.kind != "form-data" {
			if string(content) != tc.want {
				t.Fatal(tc.kind, string(content))
			}
			continue
		}
		_, params, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
		reader := multipart.NewReader(bytes.NewReader(content), params["boundary"])
		for i, want := range []string{"api-123", "binary-one", "binary-two"} {
			part, err := reader.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(part)
			if err != nil || string(data) != want || i > 0 && (part.FileName() != docs[i-1].Filename || part.FormName() != "files" || part.Header.Get("Content-Type") != docs[i-1].MIMEType) {
				t.Fatal(err, "wrong multipart part", i)
			}
		}
	}
}

type responseFunc func(*http.Request) (*http.Response, error)

func (f responseFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func httpInvocation(t *testing.T, config string) engine.Invocation {
	t.Helper()
	c := engine.Compiler{IsEntry: func(s string) bool { return s == "start" }, Resolve: func(v engine.Fields) (engine.Definition, error) {
		typ := v["type"].(string)
		kind := engine.Executable
		if typ == "start" {
			kind = engine.Root
		}
		return engine.Definition{Type: typ, Execution: kind, Version: "1", Retryable: typ == "http-request"}, nil
	}}
	p, err := c.Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"n","data":`+config+`}],"edges":[{"source":"s","target":"n"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("n")
	return engine.Invocation{Node: n, Variables: engine.NewPool(), ID: "call"}
}

func TestHTTPStatusAndLimits(t *testing.T) {
	files := &memoryFiles{}
	var requests int
	status := 401
	content := "denied"
	headers := http.Header{"Content-Type": {"text/plain"}}
	fn := httpRequest(HTTPOptions{Files: files, MaxTextSize: 12, MaxBinarySize: 20}, func(l outbound.Timeouts) *http.Client {
		if l.Read != 5*time.Second || l.Connect != 10*time.Second || l.Write != 10*time.Minute {
			t.Fatal(l)
		}
		return &http.Client{Transport: responseFunc(func(r *http.Request) (*http.Response, error) {
			requests++
			if r.Header.Get("X-Auth") != "Bearer example" {
				t.Error("authorization missing")
			}
			return &http.Response{Request: r, Header: headers, StatusCode: status, ContentLength: -1, Body: io.NopCloser(strings.NewReader(content))}, nil
		})}
	})
	config := `{"type":"http-request","url":"https://example.test","method":"GET","authorization":{"type":"api-key","config":{"type":"bearer","header":"X-Auth","api_key":"example"}},"timeout":{"read":5,"write":601}`
	normal := httpInvocation(t, config+"}")
	retry := httpInvocation(t, config+`,"retry_config":{"retry_enabled":true,"max_retries":2}}`)
	out, err := fn(t.Context(), normal, nil)
	if err != nil || out.Outputs["status_code"] != 401 || out.Outputs["body"] != "denied" || out.Outputs["files"].(engine.Value).Kind() != engine.ArrayFile {
		t.Fatal(out, err)
	}
	out, err = fn(t.Context(), retry, nil)
	var failure *engine.NodeError
	if !errors.As(err, &failure) || failure.Type != "HTTPResponseCodeError" || out.Outputs["body"] != "denied" || requests != 2 {
		t.Fatal(err, out, requests)
	}
	status = 200
	content = "0123456789012"
	if _, err = fn(t.Context(), normal, nil); !errors.As(err, &failure) || failure.Type != "ResponseSizeError" {
		t.Fatal(err)
	}
	headers.Set("Content-Disposition", `attachment; filename="../note.pdf"`)
	out, err = fn(t.Context(), normal, nil)
	if err != nil || out.Outputs["body"] != "" || files.stored != "note.pdf application/pdf "+content {
		t.Fatal(out, err, files.stored)
	}
	headers.Del("Content-Disposition")
	headers.Set("Content-Type", "application/octet-stream")
	content = `{"ok":true}`
	out, err = fn(t.Context(), normal, nil)
	if err != nil || out.Outputs["body"] != content {
		t.Fatal(out, err)
	}
	u, _ := url.Parse("https://test.example")
	_, err = (HTTPOptions{MaxTextSize: 2}).outputs(t.Context(), u, &http.Response{Header: http.Header{}, Body: io.NopCloser(strings.NewReader("abc"))})
	if err == nil {
		t.Fatal("missing size limit")
	}
}
