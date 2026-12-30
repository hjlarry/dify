package acceptance_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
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
		result, h := d.service(reader, "GET", item+"/archive"+suffix, nil, 200, map[string]string{"X-Dify-File-Result": "transfer"})
		var response struct{ File object }
		if err := json.Unmarshal(result, &response); err != nil || h.Get("Cache-Control") != "no-store" {
			t.Fatalf("transfer: %v %v", err, h)
		}
		file := response.File
		link := file["download_url"].(string)
		if !strings.HasPrefix(link, d.URL+openTransfers+"/"+file["id"].(string)+"?token=") || file["download_before"] == nil || file["expires_at"] == nil {
			t.Fatal("missing download URL or expiry")
		}
		content, _ := d.service("", "GET", strings.TrimPrefix(link, d.URL), nil, 200)
		p, err = domain.ReadPackage(content, domain.Limits{Entries: 10, Archive: 4096, Bytes: 4096})
		if err != nil || p.Display != want || file["sha256"] != fmt.Sprintf("%x", sha256.Sum256(content)) || file["size"] != float64(len(content)) {
			t.Error("invalid transfer", err)
		}
	}
	stop()
	d.env = append(d.env, "OPENAPI_MCP_ENABLED=false")
	stop = d.start("api")
	d.service(reader, "GET", item+"/archive", nil, 401)
	d.service(writer, "GET", item+"/archive", nil, 503, map[string]string{"X-Dify-File-Result": "transfer"})
	d.service(writer, "GET", item+"/archive", nil, 200)
	stop()
	d.env = append(d.env, "ENABLE_SKILL=false")
	d.start("api")
	if e := d.json(writer, "GET", openPrefix+"/workspaces/"+uuid.NewString()+"/skills", nil, 503); e["code"] != "skills_disabled" {
		t.Fatal(e)
	}
	d.json("", "GET", base, nil, 401)
}

func TestOpenSkillImports(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	base := openPrefix + "/workspaces/" + d.Tenant + "/skills"
	endpoint := base + "/imports"
	md := uploadPart{"files[SKILL.md]", "recipe.md", "---\nname: invoice\ndescription: Initial\n---\nBody\n"}
	photo := uploadPart{"files[assets/a.bin]", "a.bin", "\xff\x00"}
	d.partsJSON(d.openGrant("openapi:read", d.Tenant), endpoint, 403, md)
	d.partsJSON(token, endpoint, 422, uploadPart{"draft_hash", "", "\"1\""}, md)
	d.partsJSON(token, endpoint, 422, md, md)
	d.partsJSON(token, endpoint, 400, photo)
	if e := d.partsJSON(token, endpoint, 400, md, uploadPart{"files[skill.md]", "dup", "x"}); e["details"].([]any)[0].(object)["type"] != "case_clash" {
		t.Fatal(e)
	}
	if e := d.partsJSON(token, endpoint, 400, md, uploadPart{"files[../a]", "x", "a"}); e["code"] != "skill_package_invalid" {
		t.Fatal(e)
	}
	created := d.partsJSON(token, endpoint, 201, md, photo, uploadPart{"files[.DS_Store]", "ignored", "data"})
	if created["file_count"] != float64(2) || created["hints"].([]any)[0].(object)["op"] != "publish.skill" {
		t.Fatal(created)
	}
	id := created["id"].(string)
	if e := d.partsJSON(token, endpoint, 409, md); e["code"] != "skill_name_conflict" || e["hints"].([]any)[0].(object)["op"] != "get.skill" {
		t.Fatal(e)
	}
	target := uploadPart{"skill_id", "", strconv.Quote(id)}
	if e := d.partsJSON(token, endpoint, 409, md, target, uploadPart{"draft_hash", "", "\"0\""}); e["code"] != "draft_changed" {
		t.Fatal(e)
	}
	if e := d.partsJSON(token, endpoint, 400, uploadPart{md.field, md.name, strings.ReplaceAll(md.content, "invoice", "report")}, target); e["code"] != "skill_name_mismatch" {
		t.Fatal(e)
	}
	md.content = strings.ReplaceAll(md.content, "Initial", "Revised")
	replaced := d.partsJSON(token, endpoint, 200, target, md, uploadPart{"draft_hash", "", strconv.Quote(created["draft_hash"].(string))})
	if replaced["id"] != id || replaced["file_count"] != float64(1) {
		t.Fatal(replaced)
	}
	if row := d.json(token, "GET", base+"/"+id, nil, 200); row["description"] != "Revised" {
		t.Fatal(row)
	}
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	w, err := z.Create("folder/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte(strings.ReplaceAll(md.content, "invoice", "report"))); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	ticket := d.json(token, "POST", openTransfers, object{"folder": true}, 201)
	d.partsJSON("", strings.TrimPrefix(ticket["upload_url"].(string), d.URL), 200, uploadPart{"file", "folder.zip", archive.String()})
	if got := d.json(token, "POST", endpoint, object{"files": ticket["id"]}, 201); got["name"] != "report" {
		t.Fatal(got)
	}
	ticket = d.json(token, "POST", openTransfers, object{}, 201)
	d.partsJSON("", strings.TrimPrefix(ticket["upload_url"].(string), d.URL), 200, uploadPart{"file", "x.md", strings.ReplaceAll(md.content, "invoice", "expenses")})
	d.json(token, "POST", endpoint, object{"files": ticket["id"]}, 400)
	if got := d.json(token, "POST", endpoint, object{"files": object{"SKILL.md": ticket["id"]}}, 201); got["name"] != "expenses" {
		t.Fatal(got)
	}
}
