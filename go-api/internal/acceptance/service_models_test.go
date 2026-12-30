package acceptance_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestServiceWorkspaceModels(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	key := d.JSON("POST", "datasets/api-keys", object{}, 200)["token"].(string)
	const secret = "test-provider-private-key"
	const prefix = "models/model-types/"
	const service = "/v1/workspaces/current/" + prefix
	read := func(typ string) []any {
		t.Helper()
		catalog := d.json(key, "GET", service+typ, nil, 200)
		console := d.JSON("GET", current+prefix+typ, nil, 200)
		if !reflect.DeepEqual(console, catalog) {
			t.Fatal("model results diverged", typ)
		}
		b, _ := json.Marshal(catalog)
		if strings.Contains(string(b), secret) {
			t.Fatal("credential exposed")
		}
		return catalog["data"].([]any)
	}
	if models := read("llm"); len(models) != 0 {
		t.Fatal("unconfigured model")
	}
	d.JSON("POST", current+"model-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": secret}}, 201)
	if rows := read("llm"); len(rows) != 1 || len(rows[0].(object)["models"].([]any)) == 0 {
		t.Fatal("active model missing")
	}
	read("text-embedding")
	read("rerank")
	d.json(key, "GET", service+"invalid", nil, 400)
	_, appKey := d.publish(graphLLM)
	d.json(appKey, "GET", service+"llm", nil, 401)
	ds := d.JSON("POST", "datasets", object{"name": "Restricted", "indexing_technique": "economy"}, 201)["id"].(string)
	limited := d.JSON("POST", "datasets/api-keys", object{"dataset_ids": []string{ds}}, 200)["token"].(string)
	d.json(limited, "GET", service+"llm", nil, 403)
}
