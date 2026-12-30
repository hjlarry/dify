package acceptance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

// Exercise the Go binary through the same auth, generation, draft, publish
// and service API boundaries as Studio. A blocked builder proves that the
// plan frame is visible before the last model response can be delivered.
func TestGeneratedWorkflowJourney(t *testing.T) {
	const secret = "private-generation-credential"
	const plan = `{"mode":"workflow","app_name":"Generated","nodes":[{"id":"start","node_type":"start","label":"Start"},{"id":"model","node_type":"llm","label":"Model"},{"id":"end","node_type":"end","label":"End"}],"edges":[{"source":"start","target":"model"},{"source":"model","target":"end"}]}`
	ready := make(chan struct{})
	release := sync.OnceFunc(func() { close(ready) })
	var builders atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "management/tools" {
			mock.Reply(w, []object{})
			return
		}
		if c.Path == "dispatch/llm/invoke" {
			data := c.Body["data"].(object)
			if data["credentials"].(object)["api_key"] != secret || c.Identifier != mock.Identifier {
				t.Error("incorrect provider binding")
			}
			if data["stream"] == false {
				messages := data["prompt_messages"].([]any)
				if len(messages) != 2 {
					t.Errorf("unexpected prompt count %d", len(messages))
					http.Error(w, "bad request", 400)
					return
				}
				prompt := messages[1].(object)["content"].(string)
				reply := plan
				if strings.HasPrefix(prompt, "# Target node") {
					builders.Add(1)
					select {
					case <-ready:
					case <-r.Context().Done():
						return
					}
					switch {
					case strings.Contains(prompt, "id=start, type=start"):
						reply = `{"config":{"variables":[]}}`
					case strings.Contains(prompt, "id=model, type=llm"):
						if !strings.Contains(prompt, "provider="+mock.Provider+", name=test-chat, mode=chat") {
							t.Error("selected model missing from LLM builder")
						}
						reply = `{"config":{"model":{"name":"test-chat","provider":"langgenius/demo/demo","mode":"chat","completion_params":{}},"prompt_template":[{"role":"system","text":"Reply with hello world."}]}}`
					case strings.Contains(prompt, "id=end, type=end"):
						reply = `{"config":{"outputs":[{"variable":"answer","value_type":"string","value_selector":["model","text"]}]}}`
					default:
						t.Error("unexpected node target")
					}
				}
				mock.Send(w, mock.Delta(0, reply, "stop", nil))
				return
			}
		}
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	defer release()
	d := isolated(t, pgtest.Open(t), daemon)
	stop := d.start("api")
	d.Login()
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": secret}}, 201)
	body, _ := json.Marshal(object{"mode": "auto", "instruction": "Generate a workflow", "model_config": object{"provider": mock.Provider, "name": "test-chat", "mode": "chat"}})
	reader := d.generationStream("workflow-generate/stream", body)
	read := func(kind string) object {
		t.Helper()
		frame, err := reader.Next()
		var e object
		if err != nil || bytes.Contains(frame.Data, []byte(secret)) || json.Unmarshal(frame.Data, &e) != nil || e["event"] != kind || e["mode"] != "workflow" {
			t.Fatalf("bad %s frame: %v", kind, err)
		}
		return e
	}
	if e := read("plan"); e["app_name"] != "Generated" || len(e["nodes"].([]any)) != 3 {
		t.Fatal("wrong plan")
	}
	release()
	result := read("result")
	if _, err := reader.Next(); !errors.Is(err, io.EOF) || result["error"] != "" || builders.Load() != 3 {
		t.Fatal(err, result["error"], builders.Load())
	}
	raw, err := json.Marshal(result["graph"])
	if err != nil {
		t.Fatal(err)
	}
	app, key := d.publish(string(raw))
	stop()
	d.start("api")
	run := d.runApp(key)
	d.history(app, run, key, 1)
}

func (d *deployment) generationStream(path string, body []byte) *sse.Reader {
	t := d.T
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "POST", d.URL+"/console/api/"+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, cookie := range d.Client.Jar.Cookies(req.URL) {
		if cookie.Name == "csrf_token" {
			req.Header.Set("X-CSRF-Token", cookie.Value)
		}
	}
	resp, err := d.Client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal(resp.Status)
	}
	return sse.NewReader(resp.Body, 1<<20)
}
