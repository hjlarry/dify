package adapter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestSandboxProtocol(t *testing.T) {
	const literal = "aβ'\\{{inputs}}\n"
	calls := make(chan sandboxRequest, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sandboxRequest
		if r.URL.Path != "/sub/v1/sandbox/run" || r.Method != "POST" || r.Header.Get("X-Api-Key") != "test-sandbox" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Network {
			t.Error("invalid sandbox request")
			w.WriteHeader(400)
			return
		}
		calls <- req
		stdout := `before<<RESULT>>{"nested":{"n":"2.5e-3"},"large":9007199254740993}<<RESULT>>after`
		if req.Preload != "" {
			stdout = "<<RESULT>>hé\nnext<<RESULT>>"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": map[string]any{"stdout": stdout}})
	}))
	defer server.Close()
	c, err := NewSandbox(server.URL+"/sub", "test-sandbox", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	in := engine.Fields{"key": literal}
	b, _ := json.Marshal(in)
	encoded := base64.StdEncoding.EncodeToString(b)
	for _, lang := range []string{"python3", "javascript"} {
		out, err := c.Execute(t.Context(), lang, "keep {{inputs}} literal", in)
		if err != nil || out["large"] != json.Number("9007199254740993") || out["nested"].(engine.Fields)["n"] != 0.0025 {
			t.Fatal(out, err)
		}
		req := <-calls
		if !strings.Contains(req.Code, "keep {{inputs}} literal") || !strings.Contains(req.Code, encoded) || req.Preload != "" || (lang == "javascript") != (req.Language == "nodejs") {
			t.Fatal(req)
		}
	}
	value, err := c.Render(t.Context(), literal, in)
	if err != nil || value != "hé\nnext" {
		t.Fatal(value, err)
	}
	req := <-calls
	if !strings.Contains(req.Code, base64.StdEncoding.EncodeToString([]byte(literal))) || strings.Contains(req.Code, literal) || req.Language != "python3" || !strings.Contains(req.Preload, "SandboxedEnvironment") {
		t.Fatal(req)
	}
}

func TestSandboxRefusals(t *testing.T) {
	for _, tc := range []struct {
		code          int
		body, message string
		unknown       bool
	}{
		{503, "", "unavailable", false},
		{307, "", "status code 307", true},
		{200, `{"code":1,"message":"invalid language"}`, "invalid language", false},
		{200, `{"code":0,"data":{"error":"bad declaration"}}`, "bad declaration", false},
		{200, `{"code":0,"data":{"stdout":"unexpected private output"}}`, "no result tag", true},
		{200, `{"code":0,"data":{"stdout":"<<RESULT>>[1]<<RESULT>>"}}`, "JSON object", true},
		{200, "{}", "parse response", true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(tc.code)
			_, _ = fmt.Fprint(w, tc.body)
		}))
		c, err := NewSandbox(server.URL, "private", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Execute(t.Context(), "python3", "", nil)
		var node *engine.NodeError
		if !errors.As(err, &node) || node.Uncertain != tc.unknown || !strings.Contains(node.Message, tc.message) || strings.Contains(node.Message, "private") {
			t.Error(tc.code, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err = c.Render(ctx, "", nil); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		c.Close()
		server.Close()
	}
}

func TestParseTemplate(t *testing.T) {
	const src = "{{#a.b#}}语句'\\\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(src))
	answers := make(chan string, 3)
	answers <- "valid\n"
	answers <- "syntax-error\n"
	answers <- ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sandboxRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Network || req.Language != "python3" || req.Preload == "" || !strings.Contains(req.Code, encoded) || !strings.Contains(req.Code, ".parse(") || strings.Contains(req.Code, "语句") || strings.Contains(req.Code+req.Preload, ".render(") {
			t.Error("invalid template parsing request")
		}
		select {
		case reply := <-answers:
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"stdout": reply}})
		default:
			t.Error("extra request")
		}
	}))
	defer server.Close()
	s, err := NewSandbox(server.URL, "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ok, err := s.ParseTemplate(t.Context(), "plain {value}"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, c := range []struct{ valid, failed bool }{{true, false}, {false, false}, {false, true}} {
		if ok, err := s.ParseTemplate(t.Context(), src); ok != c.valid || (err != nil) != c.failed {
			t.Fatal(ok, err)
		}
	}
	if _, err := (*Sandbox)(nil).ParseTemplate(t.Context(), src); err == nil {
		t.Fatal("unavailable parser accepted")
	}
}

func TestSandboxPythonSignature(t *testing.T) {
	const src = "raise RuntimeError('unexpected execution')\ndef main(q, *, n): pass"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sandboxRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Network || req.Language != "python3" || !strings.Contains(req.Code, "ast.parse(") || strings.Contains(req.Code, "unexpected execution") || !strings.Contains(req.Code, base64.StdEncoding.EncodeToString([]byte(src))) {
			t.Error("unsafe parser request")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"stdout": `{"valid":true,"count":1,"parameters":["q","n"]}`}})
	}))
	defer server.Close()
	s, err := NewSandbox(server.URL, "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sig, err := s.PythonSignature(t.Context(), src)
	if err != nil || !sig.Valid || sig.Count != 1 || strings.Join(sig.Parameters, ",") != "q,n" {
		t.Fatal(sig, err)
	}
}

func TestSandboxImmutableTemplate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sandboxRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Language != "python3" || req.Network || !strings.Contains(req.Preload, "ImmutableSandboxedEnvironment") || !strings.Contains(req.Code, "ImmutableSandboxedEnvironment().from_string") || strings.Contains(req.Code, "Mail fixture") {
			t.Error("expected isolated rendering")
		}
		_, _ = fmt.Fprint(w, `{"code":0,"data":{"stdout":"<<RESULT>>Mail fixture\n<<RESULT>>"}}`)
	}))
	defer srv.Close()
	c, err := NewSandbox(srv.URL, "sandbox", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	result, err := c.RenderImmutable(t.Context(), "Mail {{name}}", map[string]any{"name": "fixture"})
	if err != nil || result != "Mail fixture\n" {
		t.Fatal(result, err)
	}
}
