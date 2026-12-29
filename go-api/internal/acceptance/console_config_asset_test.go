package acceptance_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) consoleArchive(route, filename string, raw []byte, want int) object {
	d.T.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	file, err := form.CreateFormFile("file", filename)
	if err != nil {
		d.T.Fatal(err)
	}
	if _, err = file.Write(raw); err != nil {
		d.T.Fatal(err)
	}
	if err = form.Close(); err != nil {
		d.T.Fatal(err)
	}
	var out object
	data := d.Do("POST", "/console/api/"+route, form.FormDataContentType(), &buf, want)
	if err = json.Unmarshal(data, &out); err != nil {
		d.T.Fatal(err)
	}
	return out
}

func TestConsoleAgentConfigAssets(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	name := "manual.txt"
	raw := strings.Repeat("x", 65536) + "tail"
	up := d.consoleArchive("files/upload", name, []byte(raw), 201)
	skills := "workspaces/current/skills"
	sid := d.JSON("POST", skills, object{"name": "guide", "description": "How to write"}, 201)["id"].(string)
	d.JSON("POST", skills+"/"+sid+"/publish", object{}, 200)
	var zipID, key string
	if err := db.QueryRow(t.Context(), `SELECT v.archive_tool_file_id::text,t.file_key FROM skill_versions v JOIN tool_files t ON t.id=v.archive_tool_file_id WHERE v.skill_id=$1`, sid).Scan(&zipID, &key); err != nil {
		t.Fatal(err)
	}
	archive, err := os.ReadFile(filepath.Join(d.dir, "storage", key))
	if err != nil || !bytes.HasPrefix(archive, []byte("PK")) {
		t.Fatal(err)
	}
	id := d.JSON("POST", "agent", object{"name": "Guide"}, 201)["id"].(string)
	config := object{
		"config_files":  []object{{"name": "renamed.txt", "file_kind": "upload_file", "file_id": up["id"], "size": len(raw)}, {"name": "package.zip", "file_kind": "tool_file", "file_id": zipID}},
		"config_skills": []object{{"name": "guide", "file_kind": "tool_file", "file_id": zipID}},
	}
	data, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, `UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1`, id, string(data))
	route := "agent/" + id + "/config/"
	get := func(rest string, want int) object { t.Helper(); return d.JSON("GET", route+rest, nil, want) }
	preview := get("files/renamed.txt/preview", 200)
	if preview["name"] != name || preview["truncated"] != true || preview["binary"] != false || preview["text"] != raw[:65536] {
		t.Fatal(preview["name"], preview["binary"], preview["truncated"])
	}
	zip := get("files/package.zip/preview", 200)
	if zip["binary"] != true || zip["text"] != nil {
		t.Fatal(zip)
	}
	for _, rest := range []string{"files/renamed.txt", "skills/guide"} {
		link := get(rest+"/download", 200)["url"].(string)
		target, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		file := d.Do("GET", target.RequestURI(), "", nil, 200)
		if strings.HasPrefix(rest, "files") && string(file) != raw || strings.HasPrefix(rest, "skills") && !bytes.Equal(file, archive) {
			t.Fatal(rest, len(file))
		}
	}
	inspect := get("skills/guide/inspect", 200)
	text := inspect["skill_md"].(object)["text"].(string)
	member := "skills/guide/files/"
	md := get(member+"preview?path=/SKILL.md", 200)
	if md["text"] != text || md["binary"] != false {
		t.Fatal(md)
	}
	link := get(member+"download?path=SKILL.md", 200)["url"].(string)
	if !strings.Contains(link, "version_id=") || string(d.Do("GET", link, "", nil, 200)) != text {
		t.Fatal(link)
	}
	get(member+"content?path=absent", 404)
	get(member+"content?path=..%2Fhidden", 400)
	get("files/absent/preview", 404)
	pgtest.Exec(t, db, `UPDATE upload_files SET tenant_id=gen_random_uuid() WHERE id=$1`, up["id"])
	get("files/renamed.txt/download", 404)
}
