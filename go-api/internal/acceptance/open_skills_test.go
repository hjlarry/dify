package acceptance_test

import (
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func TestOpenSkills(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	writer := d.settingsToken()
	reader := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant + "/skills"
	const console = "workspaces/current/skills"
	row := d.JSON("POST", console, object{"name": "helper", "tags": []string{"red", "green"}}, 201)
	id := row["id"].(string)
	item := base + "/" + id
	d.JSON("POST", console, object{"name": "analyze", "tags": []string{"red"}}, 201)
	d.json(reader, "GET", base+"?unexpected=x", nil, 422)
	d.json(reader, "GET", base+"/bad", nil, 404)
	list := d.json(reader, "GET", base+"?tag=red&tag=green", nil, 200)
	if list["total"] != float64(1) || len(list["data"].([]any)[0].(object)) != 8 {
		t.Fatal(list)
	}
	page := d.json(reader, "GET", base+"?limit=1&tag=red", nil, 200)
	if page["total"] != float64(2) || page["hints"].([]any)[0].(object)["op"] != "get.skill" {
		t.Fatal(page)
	}
	detail := d.json(reader, "GET", item, nil, 200)
	if len(detail) != 11 || detail["latest_version"] != nil || detail["draft_hash"] != strconv.Itoa(int(row["updated_at"].(float64))) {
		t.Fatal(detail)
	}
	d.json(reader, "POST", item+":publish", object{}, 403)
	d.json(writer, "POST", item+":publish", object{"publish_note": nil}, 422)
	pub := d.json(writer, "POST", item+":publish", object{"version_name": "First", "publish_note": "Start"}, 200)
	if len(pub) != 7 || pub["created_by"] != d.Account || pub["version_name"] != "First" {
		t.Fatal(pub)
	}
	d.JSON("PATCH", console+"/"+id, object{"display_name": "Updated"}, 200)
	latest := d.json(reader, "GET", item, nil, 200)["latest_version"].(object)
	if latest["id"] != pub["id"] || len(latest) != 6 {
		t.Fatal(latest)
	}
	versions := d.json(writer, "GET", item+"/versions", nil, 200)
	if versions["total"] != float64(1) || versions["data"].([]any)[0].(object)["id"] != pub["id"] {
		t.Fatal(versions)
	}
	d.json(reader, "GET", item+"/archive?version_id=oops", nil, 422)
	if e := d.json(reader, "GET", item+"/archive?version_id="+uuid.NewString(), nil, 404); e["code"] != "skill_version_not_found" {
		t.Fatal(e)
	}
	for suffix, want := range map[string]string{"": "Updated", "?version_id=" + pub["id"].(string): "helper"} {
		raw, h := d.service(reader, "GET", item+"/archive"+suffix, nil, 200)
		p, err := domain.ReadPackage(raw, domain.Limits{Entries: 10, Archive: 4096, Bytes: 4096})
		if err != nil || p.Display != want || h.Get("Content-Type") != "application/zip" {
			t.Fatal(p, err, h)
		}
	}
	stop()
	d.env = append(d.env, "ENABLE_SKILL=false")
	d.start("api")
	if e := d.json(writer, "GET", openPrefix+"/workspaces/"+uuid.NewString()+"/skills", nil, 503); e["code"] != "skills_disabled" {
		t.Fatal(e)
	}
	d.json("", "GET", base, nil, 401)
}
