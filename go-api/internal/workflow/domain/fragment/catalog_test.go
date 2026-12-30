package fragment

import (
	"testing"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestCanvasCatalog(t *testing.T) {
	c := Catalog(app.WorkflowDefaults(config.HTTPNode{Connect: 12, Read: 13, Write: 14, Verify: true, Retries: 1}))
	for kind := range nodeTypes {
		r := c.Describe(kind)
		schema := obj(r["schema"])
		if r["error"] != nil || obj(schema["properties"]) == nil {
			t.Fatal(kind)
		}
		for _, fields := range []Object{obj(schema["properties"]), obj(r["defaults"])} {
			for k := range fields {
				if reserved(k) {
					t.Fatal(kind, k)
				}
			}
		}
		for _, field := range list(schema["required"]) {
			if reserved(text(field)) {
				t.Fatal(kind, field)
			}
		}
	}
	for _, bad := range []string{"unknown", "iteration-start", "loop-start", "human-input-v2"} {
		if c.Describe(bad)["error"] == nil {
			t.Fatal(bad)
		}
	}
	human := obj(c.Describe("human-input")["defaults"])
	if human["timeout"] != 36 || human["recipients_spec"] != nil || human["message_template"] != nil {
		t.Fatal(human)
	}
	cfg := obj(c.Describe("http-request")["defaults"])
	if obj(cfg["timeout"])["max_connect_timeout"] != 12 || list(obj(cfg["body"])["data"]) == nil {
		t.Fatal(cfg)
	}
	obj(cfg["timeout"])["connect"] = 98
	raw := c.defaults("http-request")
	if obj(raw["timeout"])["connect"] != 12 || obj(raw["body"])["data"] != nil {
		t.Fatal("inspection mutated creation settings")
	}
}
