package transport_test

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func TestSkillPublishedPull(t *testing.T) {
	c := setup(t)
	d := c.JSON("POST", skills, object{"name": "runtime", "display_name": "Stable"}, 201)
	id := d["id"].(string)
	url := c.URL + "/inner/api/skills/" + id + "/pull"
	pull := func(key, tenant string, status int, code string) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", url+"?tenant_id="+tenant, nil)
		if err != nil {
			t.Fatal(err)
		}
		if key != "" {
			req.Header.Set("X-Inner-Api-Key", key)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || !bytes.Contains(data, []byte(code)) {
			t.Fatal(res.Status, string(data), err)
		}
		if status == 200 && (res.Header.Get("Content-Type") != "application/zip" || res.Header.Get("Content-Disposition") != "attachment; filename=runtime.zip") {
			t.Fatal(res.Header)
		}
		return data
	}
	key := "test-runtime"
	pull("", c.Tenant, 404, "Endpoint not found")
	pull(key, "", 400, "invalid_request")
	pull(key, c.Tenant, 404, "skill_not_published")
	path := skills + "/" + id
	v := c.JSON("POST", path+"/publish", object{}, 200)
	c.JSON("PATCH", path, object{"display_name": "Private"}, 200)
	pull("wrong", c.Tenant, 404, "Endpoint not found")
	pull(key, uuid.NewString(), 404, "skill_not_found")
	p, err := domain.ReadPackage(pull(key, c.Tenant, 200, ""), domain.Limits{Entries: 10, Archive: 2048, Bytes: 4096})
	if err != nil || p.Display != "Stable" {
		t.Fatal(p, err)
	}
	c.JSON("DELETE", path+"/versions/"+v["id"].(string), nil, 200)
	pull(key, c.Tenant, 404, "skill_not_published")
}
