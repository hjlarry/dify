package transport_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
)

func postFile(t *testing.T, c *consoletest.Console, endpoint, name string, data []byte, status int) object {
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	file, err := form.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(file, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	raw := c.Do("POST", "/console/api/"+endpoint, form.FormDataContentType(), &b, status)
	var out object
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSkillFiles(t *testing.T) {
	c := setup(t)
	d := c.JSON("POST", skills, object{}, 201)
	path := skills + "/" + d["id"].(string) + "/files"
	checked := c.JSON("POST", path+"/check", object{"files": []object{
		{"filename": "test.py", "size": 7}, {"filename": "a.py", "path": "test.py", "size": 7},
		{"filename": "SKILL.md", "size": 10}, {"filename": "noext", "size": 1}, {"filename": "a", "path": "../b", "size": 2},
	}}, 200)["data"].(object)
	for name, reason := range map[string]string{"SKILL.md": "file_already_exists", "a.py": "duplicate_file_path", "noext": "missing_file_extension", "a": "invalid_file_path"} {
		if checked[name].(object)["errors"].([]any)[0].(object)["code"] != reason {
			t.Fatal(checked)
		}
	}
	if ok := checked["test.py"].(object); ok["mime_type"] != "text/x-python" || len(ok["errors"].([]any)) != 0 {
		t.Fatal(ok)
	}
	postFile(t, c, skills+"/files/upload", "big.bin", make([]byte, (1<<20)+1), 413)
	data := []byte{0, 255, 254}
	v := postFile(t, c, skills+"/files/upload", "pic.bin", data, 201)
	if v["size"] != float64(len(data)) || v["hash"] == "" {
		t.Fatal(v)
	}
	c.JSON("PATCH", path, object{"operation": "upsert_tool_file", "path": "dir/pic.bin", "tool_file_id": v["id"]}, 200)
	moved := c.JSON("PATCH", path, object{"operation": "rename", "path": "dir", "target_path": "assets"}, 200)
	if moved["files"].([]any)[2].(object)["path"] != "assets/pic.bin" {
		t.Fatal(moved)
	}
	c.JSON("PATCH", path, object{"operation": "delete", "path": "SKILL.md"}, 400)
	text := "---\nname: helper\ndescription: try\n---\nTest"
	c.JSON("PUT", path, object{"files": []object{{"path": "SKILL.md", "content": text}}}, 200)
	conflict := c.JSON("PATCH", path, object{"operation": "delete", "path": "SKILL.md", "expected_updated_at": 2}, 409)
	if conflict["details"].(object)["current_file_content"] != text {
		t.Fatal(conflict)
	}
}
