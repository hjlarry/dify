package acceptance_test

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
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
		for _, key := range []string{"more_like_this", "api_based_extension_id", "external_data_tool", "external_data_tools", "rag-pipeline", "load_balancing"} {
			if bytes.Contains(raw, []byte(strconv.Quote(key))) {
				t.Errorf("%s still advertises %s", name, key)
			}
		}
	}
	if ops != 1302 {
		t.Fatalf("review documented operations after change: %d", ops)
	}
}
