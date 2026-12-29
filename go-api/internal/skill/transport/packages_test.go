package transport_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func TestSkillPackageHTTP(t *testing.T) {
	c := setup(t)
	skill := c.JSON("POST", skills, object{"name": "zip-test", "display_name": "样例", "description": "Archive demo"}, 201)
	endpoint := skills + "/" + skill["id"].(string)
	arch := func(endpoint string) []byte { return c.Do("GET", "/console/api/"+endpoint+"/export", "", nil, 200) }
	data := arch(endpoint)
	limits := domain.Limits{Archive: 4096, Bytes: 8192, Entries: 20}
	p, err := domain.ReadPackage(data, limits)
	if err != nil || p.Name != "zip-test" || p.Display != "样例" {
		t.Fatal(p, err)
	}
	if out := postFile(t, c, skills+"/import", "other.zip", data, 400); out["code"] != "skill_name_conflict" {
		t.Fatal(out)
	}
	p.Name = "zip-copy"
	data, _, err = p.Archive(limits, nil)
	if err != nil {
		t.Fatal(err)
	}
	copied := postFile(t, c, skills+"/import", "skill.zip", data, 201)
	if copied["name"] != p.Name || copied["id"] == skill["id"] || copied["display_name"] != p.Display {
		t.Fatal(copied)
	}
	if out := postFile(t, c, skills+"/import", "bad.zip", []byte("bad"), 400); out["code"] != "invalid_skill_package" {
		t.Fatal(out)
	}
	if out := postFile(t, c, skills+"/import", "big.zip", make([]byte, 4<<20+1), 400); out["code"] != "archive_too_large" {
		t.Fatal(out)
	}
	c.JSON("POST", skills+"/import", nil, 400)
}
