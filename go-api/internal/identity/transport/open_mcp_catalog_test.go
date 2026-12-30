package transport

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
)

func allOpenOps(t *testing.T) *OpenAPI {
	t.Helper()
	var shipped struct{ Ops map[string]json.RawMessage }
	if err := json.Unmarshal(catalogSource, &shipped); err != nil {
		t.Fatal(err)
	}
	o := NewOpenAPI(Console{Auth: &usecase.Console{}})
	for name := range shipped.Ops {
		if o.routes[name] == nil {
			o.Handle(name, domain.OpenPolicy{}, func(http.ResponseWriter, *http.Request, domain.OpenCaller) { t.Fatal("discovery called the operation") })
		}
	}
	o.Register(http.NewServeMux())
	return o
}

func TestOpenMCPDiscovery(t *testing.T) {
	o := allOpenOps(t)
	catalog := o.callableOps("")
	for _, op := range []string{"run.console_app.chat", "switch.workspace"} {
		if _, found := catalog[op]; found {
			t.Error("exposed", op)
		}
	}
	for name, op := range catalog {
		first := op.describe(name)
		if first["tool"] != "dify_"+op.Effect || !reflect.DeepEqual(first, op.describe(name)) {
			t.Errorf("unstable description %s", name)
		}
		for _, example := range first["examples"].([]map[string]any) {
			for _, key := range first["input"].(map[string]any)["required"].([]any) {
				if _, ok := example["input"].(map[string]any)[key.(string)]; !ok {
					t.Error(name, key)
				}
			}
		}
	}
	page := catalog.find("", 0)
	if page["total"] != len(catalog) || page["next_offset"] != 20 || len(page["ops"].([]map[string]any)) != 20 {
		t.Fatal(page)
	}
	if !reflect.DeepEqual(catalog.find("queries", 0), catalog.find("query", 0)) || catalog.find("worksp", 0)["total"].(int) < 2 {
		t.Error("word matching")
	}
	if _, ok := o.callableOps("dpat_")["get.workspace.member"]; ok {
		t.Error("personal token management access")
	}
	if _, ok := o.callableOps("sk-")["get.workspace"]; !ok {
		t.Error("resource token discovery")
	}
	if _, ok := o.callableOps("dfoe_")["get.workspace"]; ok {
		t.Error("external token discovery")
	}
}
