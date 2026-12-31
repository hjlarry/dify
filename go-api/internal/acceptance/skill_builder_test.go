package acceptance_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestSkillBuilderJourney(t *testing.T) {
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path != "dispatch/llm/invoke" {
			if !mock.Model(w, call) {
				t.Error(call.Path)
				http.NotFound(w, r)
			}
			return
		}
		data := call.Body["data"].(object)
		messages := data["prompt_messages"].([]any)
		prompt := messages[1].(object)["content"].(string)
		if data["stream"] != true || !strings.Contains(prompt, "<authoring_stage>existing_skill") || !strings.Contains(prompt, "--- SKILL.md ---") {
			t.Error("incorrect builder input")
		}
		plan := object{"reply": "Updated", "suggestions": []string{"Export as PDF"}, "operations": []object{
			{"operation": "upsert_text", "path": "references/sample.md", "content": "# Sample"},
			{"operation": "upsert_text", "path": "scripts/export.txt", "content": "Example"},
		}}
		if strings.HasSuffix(prompt, "invalid operation") {
			plan["operations"] = []object{{"operation": "delete", "path": "SKILL.md"}}
		}
		raw, _ := json.Marshal(plan)
		half := len(raw) / 2
		mock.Send(w, mock.Delta(0, string(raw[:half]), "", nil))
		mock.Send(w, mock.Delta(1, string(raw[half:]), "stop", object{"prompt_tokens": 15, "completion_tokens": 30, "total_tokens": 45}))
	})
	db := pgtest.Open(t)
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	const skills = "workspaces/current/skills"
	skill := d.JSON("POST", skills, object{"name": "test-skill"}, 201)
	endpoint := skills + "/" + skill["id"].(string)
	stream := func(body object) []object {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, err := http.NewRequestWithContext(t.Context(), "POST", d.URL+"/console/api/"+endpoint+"/assist/messages", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for _, cookie := range d.Client.Jar.Cookies(req.URL) {
			if cookie.Name == "csrf_token" {
				req.Header.Set("X-CSRF-Token", cookie.Value)
			}
		}
		res, err := d.Client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatal(err, res.StatusCode, string(b))
		}
		return d.events(b, res.Header)
	}
	d.JSON("POST", endpoint+"/assist/messages", object{"message": ""}, 400)
	if e := stream(object{"message": "draft"}); e[len(e)-1]["code"] != "default_model_not_configured" {
		t.Fatal(e)
	}
	d.openModel()
	if e := stream(object{"message": "read", "attachments": []object{{"tool_file_id": uuid.NewString(), "name": "test.txt"}}}); e[len(e)-1]["code"] != "skill_assistant_attachment_missing" {
		t.Fatal(e)
	}
	e := stream(object{"message": "draft"})
	if len(e) != 8 || e[0]["stage"] != "reading_draft" || e[2]["answer"] != "Updated" || e[6]["event"] != "skill_detail_updated" || len(e[6]["operations"].([]any)) != 2 || e[7]["event"] != "message_end" {
		t.Fatal(e)
	}
	if e = stream(object{"message": "invalid operation", "model": object{"model": "test-chat", "provider": mock.Provider}}); e[len(e)-1]["code"] != "invalid_skill_assistant_response" {
		t.Fatal(e)
	}
	files := d.JSON("GET", endpoint, nil, 200)["files"].([]any)
	if len(files) != 5 || files[2].(object)["content"] != "# Sample" || files[4].(object)["content"] != "Example" {
		t.Fatal(files)
	}
}
