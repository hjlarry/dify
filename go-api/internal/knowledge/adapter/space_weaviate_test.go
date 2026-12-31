package adapter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceWeaviateQueries(t *testing.T) {
	scope := domain.SpaceIndex{IndexVersion: "database-fts@2"}
	for _, item := range []struct{ query, fields, op string }{
		{"English", `["text"]`, "operator:Or,minimumOrTokensMatch:1"},
		{"测试", `["text_zh"]`, "operator:Or,minimumOrTokensMatch:1"},
		{"\U00020000", `["text_zh"]`, "operator:Or,minimumOrTokensMatch:1"},
		{"中文 abc", `["text","text_zh"]`, "operator:And"},
		{"中文 42", `["text","text_zh"]`, "operator:And"},
	} {
		raw, _ := json.Marshal(item.query)
		query := spaceBM25(domain.SpaceRequest{Scope: scope, Query: item.query})
		if !strings.Contains(query, item.fields) || !strings.Contains(query, item.op) || !strings.Contains(query, string(raw)) {
			t.Fatal(query)
		}
	}
	input := domain.SpaceRequest{Scope: domain.SpaceIndex{IndexVersion: "legacy"}, Query: "a\"b"}
	if q := spaceBM25(input); !strings.Contains(q, `query:"a\"b"`) || !strings.Contains(q, "operator:And") {
		t.Fatal(q)
	}
}

func TestSpaceWeaviateSchema(t *testing.T) {
	for _, scope := range []domain.SpaceIndex{{Kind: "dense", Dimension: 256}, {IndexVersion: "legacy"}, {IndexVersion: "database-fts@2"}} {
		name := "Knowledgefs_example"
		var config spaceClass
		body, _ := json.Marshal(spaceClassBody(name, scope))
		if json.Unmarshal(body, &config) != nil || !config.valid(name, scope) {
			t.Fatal(config)
		}
		config.MultiTenancyConfig.Enabled = true
		if config.valid(name, scope) {
			t.Fatal("multi-tenant class accepted")
		}
		config.MultiTenancyConfig.Enabled = false
		if scope.Text() {
			config.Properties[0].Tokenization = "field"
		} else {
			config.VectorIndexConfig.Distance = "dot"
		}
		if config.valid(name, scope) {
			t.Fatal("incompatible class accepted")
		}
	}
}

func TestSpaceWeaviateReplicated(t *testing.T) {
	ctx := t.Context()
	const name = "Knowledgefs_test"
	scope := domain.SpaceIndex{Kind: "dense", Dimension: 2}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing authorization")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/schema/" + name:
			body := spaceClassBody(name, scope)
			body["replicationConfig"] = fields{"factor": 3}
			_ = json.NewEncoder(w).Encode(body)
		case "POST /v1/graphql":
			var body struct{ Query string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || !strings.Contains(body.Query, "consistencyLevel:ALL") || !strings.Contains(body.Query, `valueText:["allowed"]`) {
				t.Error(body)
			}
			_, _ = w.Write([]byte(`{"data":{"Get":{"Knowledgefs_test":[{"_additional":{"id":"allowed","distance":0.25}}]}}}`))
		case "POST /v1/batch/objects":
			if r.URL.Query().Get("consistency_level") != "ALL" {
				t.Error("write consistency")
			}
			_, _ = w.Write([]byte(`[{"id":"other","result":{"status":"SUCCESS"}}]`))
		case "DELETE /v1/batch/objects":
			if r.URL.Query().Get("consistency_level") != "ALL" {
				t.Error("delete consistency")
			}
			_, _ = w.Write([]byte(`{"results":{"failed":0}}`))
		default:
			t.Error(r.Method, r.URL)
		}
	}))
	defer server.Close()
	c, err := (Weaviate{Endpoint: domain.VectorEndpoint{URL: server.URL, Key: "fixture"}}).SpaceClient()
	if err != nil {
		t.Fatal(err)
	}
	r := domain.SpaceRequest{Scope: scope, Operation: "search", IDs: []string{"allowed"}, Vector: []float64{1, 0}, Limit: 3}
	result, err := c.Execute(ctx, "knowledgefs_test", r)
	if err != nil || len(result.Matches) != 1 || *result.Matches[0].Score != .75 {
		t.Fatal(result, err)
	}
	r.Operation = "delete"
	if _, err = c.Execute(ctx, "knowledgefs_test", r); err == nil {
		t.Fatal("remaining points ignored")
	}
	r.Operation = "upsert"
	r.Points = []domain.SpacePoint{{ID: "allowed"}}
	if _, err = c.Execute(ctx, "knowledgefs_test", r); err == nil {
		t.Fatal("incorrect acknowledgement")
	}
}
