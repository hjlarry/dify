package domain

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
)

func TestPersonalConnectionRequirements(t *testing.T) {
	const graph = `{"nodes":[
 {"id":"a","data":{"type":"tool","credential_source":"reuse_node","reuse_node_id":"z"}},
 {"id":"b","type":"custom-note","data":{"type":"tool","credential_source":"end_user"}},
 {"id":"z","data":{"type":"tool","title":"Search","tool_name":"find","provider_id":"jina","credential_source":"end_user","test_credential_id":"debug","end_user_auth":{"purpose":"查","allowed_credential_types":["oauth2","api-key"],"oauth_client_type":"default"}}},
 {"id":"m","data":{"type":"tool","tool_name":"read","provider_id":"jina","credential_source":"end_user","end_user_auth":{"purpose":"read","allowed_credential_types":["api-key"]}}}
 ]}`
	var g PublishedGraph
	if err := json.Unmarshal([]byte(graph), &g); err != nil {
		t.Fatal(err)
	}
	reqs, err := g.ConnectionRequirements()
	if err != nil || len(reqs) != 2 || reqs[0].Provider != "langgenius/jina_tool/jina" || reqs[0].Title != "Search" || reqs[1].Title != "m" || !slices.Equal(reqs[0].Methods, []string{"api-key", "oauth2"}) {
		t.Fatal(reqs, err)
	}
	c := connection.ContractFor("t", "a", reqs)
	if len(c.Providers) != 1 || len(c.Providers[0].Clients) != 1 || c.Providers[0].Clients[0].Source != "platform" {
		t.Fatal(c)
	}
	c.Providers[0].Artifact = "v1"
	got, err := c.Canonical()
	if err != nil || got != `{"app_id":"a","providers":[{"oauth_clients":[{"configuration_id":null,"fingerprint":null,"source":"platform"}],"plugin_unique_identifier":"v1","provider":"langgenius/jina_tool/jina"}],"requirements":[{"allowed_credential_types":["api-key"],"node_id":"m","node_ids":["m"],"oauth_client_type":null,"provider":"langgenius/jina_tool/jina","purpose":"read","tool_name":"read"},{"allowed_credential_types":["api-key","oauth2"],"node_id":"z","node_ids":["a","z"],"oauth_client_type":"default","provider":"langgenius/jina_tool/jina","purpose":"\u67e5","tool_name":"find"}],"tenant_id":"t"}` {
		t.Fatal(got, err)
	}
	if !slices.Equal(reqs[0].Nodes, []string{"z", "a"}) {
		t.Fatal("canonicalization changed display order")
	}
	for _, bad := range []string{strings.Replace(graph, "jina", "a/b", 1), strings.Replace(graph, "api-key", "oauth2", 1), strings.Replace(graph, "purpose", "other", 1)} {
		var invalid PublishedGraph
		if err = json.Unmarshal([]byte(bad), &invalid); err != nil {
			t.Fatal(err)
		}
		if _, err = invalid.ConnectionRequirements(); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
