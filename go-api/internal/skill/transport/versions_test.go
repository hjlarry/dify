package transport_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func TestSkillVersionsHTTP(t *testing.T) {
	c := setup(t)
	d := c.JSON("POST", skills, object{"name": "team-tools"}, 201)
	endpoint := skills + "/" + d["id"].(string)
	history := endpoint + "/versions"
	files := endpoint + "/files"
	binary := []byte{0, 1, 255}
	b := postFile(t, c, skills+"/files/upload", "photo.jpg", binary, 201)
	c.JSON("PATCH", files, object{"operation": "upsert_tool_file", "tool_file_id": b["id"], "path": "images/photo.jpg"}, 200)
	c.JSON("POST", endpoint+"/publish", object{"version_name": strings.Repeat("x", 129)}, 400)
	result := c.JSON("POST", endpoint+"/publish", object{"version_name": "  V1  ", "publish_note": "Ready"}, 200)
	id := result["id"].(string)
	if result["version_name"] != "V1" || result["is_latest"] != true || result["published_by_name"] != nil {
		t.Fatal(result)
	}
	if l := c.JSON("GET", history, nil, 200)["data"].([]any); len(l) != 1 || l[0].(object)["published_by_name"] == nil {
		t.Fatal(l)
	}
	single := history + "/" + id
	if v := c.JSON("GET", single, nil, 200); len(v["files"].([]any)) != 2 {
		t.Fatal(v)
	}
	if v := c.JSON("PATCH", single, object{"publish_note": "Beta"}, 200); v["version_name"] != "" || v["publish_note"] != "Beta" {
		t.Fatal(v)
	}
	for _, suffix := range []string{"", "&version_id=" + id} {
		f := c.JSON("GET", files+"/preview?path=SKILL.md"+suffix, nil, 200)
		if f["mime_type"] != "text/markdown" || domain.Digest([]byte(f["content"].(string))) != f["hash"] || len(f) != 5 {
			t.Fatal(f)
		}
		c.JSON("GET", files+"/preview?path=images/photo.jpg"+suffix, nil, 415)
		c.JSON("GET", files+"/preview?path=images"+suffix, nil, 404)
		c.JSON("GET", files+"/preview?path=../x"+suffix, nil, 400)
		body := c.Do("GET", "/console/api/"+files+"/content?path=images/photo.jpg&download=1"+suffix, "", nil, 200)
		if !bytes.Equal(body, binary) {
			t.Fatal(body)
		}
	}
	c.JSON("PATCH", files, object{"operation": "delete", "path": "images/photo.jpg"}, 200)
	c.JSON("GET", files+"/content?path=images/photo.jpg", nil, 404)
	c.JSON("POST", endpoint+"/restore", object{}, 400)
	restored := c.JSON("POST", endpoint+"/restore", object{"version_id": id}, 200)
	if len(restored["files"].([]any)) != 3 || restored["latest_published_version_id"] != id {
		t.Fatal(restored)
	}
	if r := c.JSON("DELETE", single, nil, 200); r["latest_published_version_id"] != nil || r["deleted"] != true {
		t.Fatal(r)
	}
	c.JSON("GET", single, nil, 404)
	c.JSON("GET", files+"/preview?path=SKILL.md&version_id="+id, nil, 404)
}
