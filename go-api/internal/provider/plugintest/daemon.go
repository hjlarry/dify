// Package plugintest serves deterministic plugin-daemon responses over a
// loopback HTTP connection. No real installation or provider account is used.
package plugintest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const Key = "local-test-daemon-key"

type Call struct {
	Method, Tenant, Path, Plugin, Identifier string
	Query                                    url.Values
	Body                                     map[string]any
}

type Daemon struct {
	URL   string
	mu    sync.Mutex
	calls []Call
}

func New(t testing.TB, respond func(http.ResponseWriter, *http.Request, Call)) *Daemon {
	t.Helper()
	d := new(Daemon)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != Key {
			http.Error(w, "missing API key", http.StatusUnauthorized)
			return
		}
		route, ok := strings.CutPrefix(r.URL.Path, "/inner/plugin/")
		tenant, path, found := strings.Cut(route, "/")
		if !ok || !found || tenant == "" {
			http.Error(w, "invalid route", 404)
			return
		}
		call := Call{Method: r.Method, Tenant: tenant, Path: path, Plugin: r.Header.Get("X-Plugin-ID"), Identifier: r.Header.Get("X-Plugin-Unique-Identifier"), Query: r.URL.Query()}
		if r.Header.Get("Content-Type") == "application/json" {
			if err := json.NewDecoder(r.Body).Decode(&call.Body); err != nil {
				http.Error(w, "invalid payload", 400)
				return
			}
		}
		d.mu.Lock()
		d.calls = append(d.calls, call)
		d.mu.Unlock()
		respond(w, r, call)
	}))
	d.URL = server.URL + "/inner/"
	t.Cleanup(server.Close)
	return d
}

func (d *Daemon) Calls() []Call {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Call(nil), d.calls...)
}

func Reply(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "", "data": data})
}

func Send(w http.ResponseWriter, data any) {
	b, _ := json.Marshal(map[string]any{"code": 0, "message": "", "data": data})
	w.Header().Set("Content-Type", "text/event-stream")
	// Split a JSON response in the middle of an HTTP chunk, like a real stream.
	mid := len(b) / 2
	_, _ = io.Copy(w, bytes.NewReader(append([]byte("data: "), b[:mid]...)))
	w.(http.Flusher).Flush()
	_, _ = fmt.Fprintf(w, "%s\r\n\r\n", b[mid:])
	w.(http.Flusher).Flush()
}

func Delta(index int, content any, finish string, usage map[string]any) map[string]any {
	return map[string]any{"model": "test-chat", "delta": map[string]any{"index": index, "message": map[string]any{"role": "assistant", "content": content}, "finish_reason": finish, "usage": usage}}
}
