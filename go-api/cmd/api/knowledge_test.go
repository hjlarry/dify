package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	apprepo "github.com/langgenius/dify/go-api/internal/app/repo"
	apphttp "github.com/langgenius/dify/go-api/internal/app/transport"
	app "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestSharedKnowledgeTags(t *testing.T) {
	type obj = map[string]any
	c := consoletest.New(t, config.Config{})
	store := &apprepo.Store{Pool: c.Storage.PG}
	knowledge.Register(c.Mux, c.Storage, c.Auth, c.Required, knowledge.Dependencies{Tags: store})
	apphttp.API{Service: &app.Service{Auth: c.Auth, Apps: store}, Required: c.Required}.Register(c.Mux)
	c.Start()
	c.Login()
	key := c.JSON("POST", "datasets/api-keys", obj{}, 200)["token"].(string)
	call := func(method, path string, body obj, want int) any {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, c.URL+"/v1/datasets"+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		r, err := c.Client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }()
		b, err = io.ReadAll(r.Body)
		if err != nil || r.StatusCode != want {
			t.Fatalf("%s %s got %d: %s %v", method, path, r.StatusCode, b, err)
		}
		if want == 204 {
			return nil
		}
		var out any
		if err = json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := c.JSON("POST", "datasets", obj{"name": "绑定"}, 201)["id"].(string)
	second := c.JSON("POST", "datasets", obj{"name": "其他"}, 201)["id"].(string)
	tag := c.JSON("POST", "tags", obj{"name": "研发", "type": "knowledge"}, 200)["id"].(string)
	appTag := c.JSON("POST", "tags", obj{"name": "研发", "type": "app"}, 200)["id"].(string)
	call("PATCH", "/tags", obj{"tag_id": appTag, "name": "denied"}, 404)
	other := call("POST", "/tags", obj{"name": "市场"}, 200).(obj)["id"].(string)
	for range 2 {
		call("POST", "/tags/binding", obj{"target_id": first, "tag_ids": []string{tag, tag, appTag}}, 204)
	}
	call("POST", "/tags/binding", obj{"target_id": second, "tag_ids": []string{other}}, 204)
	if result := call("GET", "/"+first+"/tags", nil, 200).(obj); result["total"] != 1.0 || result["data"].([]any)[0].(obj)["id"] != tag {
		t.Fatal(result)
	}
	if result := c.JSON("GET", "datasets?tag_ids="+tag, nil, 200); result["total"] != 1.0 || result["data"].([]any)[0].(obj)["id"] != first {
		t.Fatal(result)
	}
	global := key
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by) VALUES(uuid_generate_v4(),$1,'key','track','sk-tags',$2)", c.Tenant, c.Account)
	pgtest.Exec(t, c.Storage.PG, "INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,dataset_id) SELECT uuid_generate_v4(),id,'knowledge',$1 FROM resource_access_tokens WHERE token='sk-tags'", first)
	key = "sk-tags"
	if tags := call("GET", "/tags", nil, 200).([]any); len(tags) != 1 || tags[0].(obj)["id"] != tag || tags[0].(obj)["binding_count"] != "1" {
		t.Fatal(tags)
	}
	call("POST", "/tags/unbinding", obj{"target_id": second, "tag_id": other}, 403)
	key = global
	call("POST", "/tags/unbinding", obj{"target_id": first, "tag_id": tag}, 204)
	call("PATCH", "/tags", obj{"name": "发布", "tag_id": other}, 200)
	call("DELETE", "/tags", obj{"tag_id": other}, 204)
	if tags := call("GET", "/tags", nil, 200).([]any); len(tags) != 1 || tags[0].(obj)["binding_count"] != "0" {
		t.Fatal(tags)
	}
}
