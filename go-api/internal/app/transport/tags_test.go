package transport_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestTagsAndFiltering(t *testing.T) {
	f := setup(t)
	tag := func(kind, name string) string {
		t.Helper()
		v := f.call("POST", "/tags", fmt.Sprintf(`{"type":%q,"name":%q}`, kind, name), 200)
		if v["binding_count"] != "0" {
			t.Fatal(v)
		}
		return v["id"].(string)
	}
	a := tag("app", "Sales_%")
	b := tag("app", "Docs")
	c := tag("knowledge", "Docs")
	tag("skill", "Ops")
	f.call("POST", "/tags", `{"type":"skill","name":"ops"}`, 400)
	f.call("POST", "/tags", `{"type":"app","name":"Sales_%"}`, 400)
	foreign := uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO tags(id,tenant_id,name,type,created_by) VALUES($1,$2,'private','app',$3)`, foreign, uuid.NewString(), f.account)
	f.call("PATCH", "/tags/"+foreign, `{"name":"reject"}`, 404)
	f.call("DELETE", "/tags/"+foreign, "", 404)
	x := f.call("POST", "/apps", `{"mode":"workflow","name":"X"}`, 201)["id"].(string)
	y := f.call("POST", "/apps", `{"mode":"workflow","name":"Y"}`, 201)["id"].(string)
	req := func(id string, tags ...string) string {
		raw, _ := json.Marshal(map[string]any{"type": "app", "target_id": id, "tag_ids": tags})
		return string(raw)
	}
	f.call("POST", "/tag-bindings", req(uuid.NewString(), a), 404)
	f.call("POST", "/tag-bindings", req(y, a), 200)
	var wg sync.WaitGroup
	for range 9 {
		wg.Go(func() {
			if status, raw, err := f.send("POST", "/tag-bindings", req(x, a, b, c, a, foreign)); err != nil || status != 200 {
				t.Error(status, err, string(raw))
			}
		})
	}
	wg.Wait()
	filters := "/apps?tag_ids=" + a + "&tag_ids=" + b
	page := f.call("GET", filters, "", 200)
	if page["total"] != float64(1) || len(page["data"].([]any)[0].(map[string]any)["tags"].([]any)) != 2 {
		t.Fatal(page)
	}
	status, raw, err := f.send("GET", "/tags?type=app&keyword=%25", "")
	var list []map[string]any
	if err != nil || status != 200 || json.Unmarshal(raw, &list) != nil || len(list) != 1 || list[0]["binding_count"] != "2" {
		t.Fatal(err, status, string(raw))
	}
	if renamed := f.call("PATCH", "/tags/"+b, `{"name":"ABC","type":"knowledge"}`, 200); renamed["binding_count"] != "1" || renamed["type"] != "app" {
		t.Fatal(renamed)
	}
	f.call("POST", "/tag-bindings/remove", req(x, b), 200)
	if got := f.call("GET", filters, "", 200)["total"]; got != float64(0) {
		t.Fatal(got)
	}
	f.call("DELETE", "/tags/"+a, "", 204)
	var n int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM tag_bindings").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
