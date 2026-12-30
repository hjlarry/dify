package acceptance_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

// Captured from Studio snapshotCanvas and privateDraft on a new Start.
// Block the provider before final_result until the actual HTTP client
// receives its preview, including the last partial argument fragment.
func TestFragmentJourney(t *testing.T) {
	fragmentJourney(t)
}

const canvasInput = `{"instruction":"增加模型和输出节点","available_types":["start","llm","end"],"nodes":[{"id":"start","title":"Start","type":"start","position":{"x":0,"y":0},"outputs":[],"distance":100}],"links":[],"origin":{"x":340,"y":0},"draft":{"nodes":[{"id":"start","parent":"","data":{"title":"Start","desc":"","type":"start","variables":[]},"protected":false,"outputs":[],"handles":[]}],"links":[]}}`

func fragmentJourney(t *testing.T) (*deployment, func(), string, []object) {
	const edit = `{"operations":[{"kind":"llm","id":"m","prompt":"Say hello world."},{"kind":"end","id":"e","inputs":[{"name":"answer","source":"m","output":"text"}]},{"kind":"link","id":"start","target":"m"},{"kind":"link","id":"m","target":"e"}]}`
	const secret = "private-canvas-key"
	ready := make(chan struct{})
	release := sync.OnceFunc(func() { close(ready) })
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path == "dispatch/llm/invoke" {
			data := c.Body["data"].(object)
			tools, _ := data["tools"].([]any)
			if len(tools) > 0 {
				if data["stream"] != true || data["credentials"].(object)["api_key"] != secret || c.Identifier != mock.Identifier || len(tools) != 19 {
					t.Error("unexpected model or tool context")
				}
				send := func(i int, id, name, args, finish string) {
					chunk := mock.Delta(i, "", finish, nil)
					msg := chunk["delta"].(object)["message"].(object)
					msg["tool_calls"] = []any{object{"id": id, "type": "function", "function": object{"name": name, "arguments": args}}}
					mock.Send(w, chunk)
				}
				send(0, "a", "apply_edits", edit[:len(edit)-1], "")
				send(1, "a", "", "}", "")
				select {
				case <-ready:
				case <-r.Context().Done():
					return
				}
				send(2, "b", "final_result", "{}", "tool_calls")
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
	app := d.JSON("POST", "apps", object{"name": "Canvas", "mode": "workflow"}, 201)["id"].(string)
	path := "apps/" + app
	reader := d.generationStream(path+"/workflow-fragment", []byte(canvasInput))
	var changes []object
	done := false
	for {
		f, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		var ev object
		if err != nil || done || bytes.Contains(f.Data, []byte(secret)) || json.Unmarshal(f.Data, &ev) != nil {
			t.Fatal(err, "invalid fragment event")
		}
		switch ev["event"] {
		case "generation_progress", "outline":
		case "plan", "result":
			if ev["provider"] != mock.Provider || ev["model"] != "test-chat" {
				t.Fatal("incorrect identity")
			}
			p := ev["plan"].(object)
			if len(p["operations"].([]any)) != 0 {
				t.Fatal("raw edits exposed")
			}
			change := p["changes"].(object)
			changes = append(changes, change)
			if ev["event"] == "plan" {
				if len(changes) != 1 || len(change["nodes"].([]any)) != 2 || len(change["links"].([]any)) != 2 {
					t.Fatal("partial group")
				}
				release()
			} else {
				if len(changes) != 2 || len(change["nodes"].([]any))+len(change["links"].([]any)) != 0 {
					t.Fatal("unexpected final changes")
				}
				done = true
			}
		default:
			t.Fatal(ev["event"], ev["message"])
		}
	}
	if !done {
		t.Fatal("no final_result")
	}
	return d, stop, app, changes
}
