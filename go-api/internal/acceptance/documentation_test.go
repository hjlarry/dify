package acceptance_test

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

var routeParameter = regexp.MustCompile(`<(?:[^:>]+:)?([^>]+)>`)

func retainedOperations(t *testing.T) [][2]string {
	rules := exclusions(t)
	var ops [][2]string
	for _, r := range inventory(t, "routes") {
		if excluded(r, rules) == "" {
			ops = append(ops, [2]string{r[0], routeParameter.ReplaceAllString(r[1], "{$1}")})
		}
	}
	return ops
}

func TestRetainedDocumentation(t *testing.T) {
	var allowed = map[[2]string]bool{}
	for _, op := range retainedOperations(t) {
		allowed[op] = true
	}
	// FastOpenAPI describes absolute paths. Each other document supplies a base URL.
	prefixes := map[string]string{"api": "/api", "console_api": "/console/api", "v1": "/v1", "mcp": "/mcp", "inner_api": "/inner/api", "openapi_v1": "/openapi/v1", "files": "/files", "fastopenapi": ""}
	refs := regexp.MustCompile(`"\$ref":"#/components/schemas/([^"]+)"`)
	forbidden := []string{"api_based_extension_id", "external_data_tool", "load_balancing"}
	for _, rule := range exclusions(t) {
		forbidden = append(forbidden, rule.Identifiers...)
	}
	ops := 0
	for name, prefix := range prefixes {
		raw, err := os.ReadFile("../platform/httpserver/apidocs/specs/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			OpenAPI    string
			Servers    []struct{ URL string }
			Paths      map[string]map[string]json.RawMessage
			Components struct{ Schemas map[string]json.RawMessage }
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.HasPrefix(doc.OpenAPI, "3.") || len(doc.Paths) == 0 || prefix != "" && (len(doc.Servers) != 1 || doc.Servers[0].URL != prefix) {
			t.Fatal(name, "missing OpenAPI version, base URL or paths")
		}
		for path, item := range doc.Paths {
			for method := range item {
				if method == "parameters" {
					continue
				}
				key := [2]string{strings.ToUpper(method), prefix + path}
				if !allowed[key] {
					t.Errorf("%s advertises a removed or unknown operation %s", name, key)
				}
				ops++
			}
		}
		for _, match := range refs.FindAllSubmatch(raw, -1) {
			if _, present := doc.Components.Schemas[string(match[1])]; !present {
				t.Errorf("%s missing %s", name, match[1])
			}
		}
		for _, key := range forbidden {
			if bytes.Contains(raw, []byte(strconv.Quote(key))) {
				t.Errorf("%s still advertises %s", name, key)
			}
		}
	}
	if ops != 1302 {
		t.Fatalf("review documented operations after change: %d", ops)
	}
}

func TestDocumentationJourney(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	stop := d.start("api")
	for _, prefix := range []string{"/api", "/console/api", "/files", "/mcp", "/inner/api", "/openapi/v1", "/v1", "/fastopenapi"} {
		page := "/swagger-ui.html"
		switch prefix {
		case "/fastopenapi":
			page = "/docs"
			d.service("", "GET", prefix+"/redoc", nil, 200)
		case "/v1":
			if d.json("", "GET", prefix+"/", nil, 200)["api_version"] != "v1" {
				t.Fatal("service API welcome")
			}
		default:
			_, h := d.service("", "GET", prefix+"/", nil, 404)
			if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
				t.Fatal(prefix, h)
			}
		}
		html, _ := d.service("", "GET", prefix+page, nil, 200)
		if !bytes.Contains(html, []byte(prefix+"/openapi.json")) || !bytes.Contains(html, []byte("/swaggerui/swagger-ui-bundle.js")) {
			t.Fatal(prefix, string(html))
		}
		doc, h := d.service("", "GET", prefix+"/openapi.json", nil, 200)
		if h.Get("Content-Type") != "application/json" || !json.Valid(doc) || !bytes.Contains(doc, []byte(`"paths":{`)) {
			t.Fatal(prefix, h)
		}
	}
	for _, asset := range []string{"swagger-ui-bundle.js", "swagger-ui-standalone-preset.js", "swagger-ui.css", "favicon-32x32.png", "files/droid-sans-latin-400.woff2"} {
		data, h := d.service("", "GET", "/swaggerui/"+asset, nil, 200)
		if len(data) < 300 || h.Get("Content-Type") == "" {
			t.Fatal(asset, len(data), h)
		}
	}
	d.service("", "GET", "/swaggerui/other", nil, 404)
	stop()
	d.env = append(d.env, "SWAGGER_UI_PATH=/docs/ui", "OPENAPI_ENABLED=false")
	stop = d.start("api")
	d.service("", "GET", "/api/docs/ui", nil, 200)
	d.service("", "GET", "/api/swagger-ui.html", nil, 404)
	d.service("", "GET", "/openapi/v1/openapi.json", nil, 404)
	d.service("", "GET", "/fastopenapi/docs", nil, 200)
	stop()
	d.env = append(d.env, "SWAGGER_UI_ENABLED=false")
	d.start("api")
	for _, page := range []string{"/api/docs/ui", "/console/api/openapi.json", "/fastopenapi/docs", "/fastopenapi/redoc", "/v1/openapi.json"} {
		d.service("", "GET", page, nil, 404)
	}
	d.service("", "GET", "/swaggerui/swagger-ui.css", nil, 200)
}
