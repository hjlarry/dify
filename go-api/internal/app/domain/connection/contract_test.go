package connection

import "testing"

func TestPersonalConnectionApproval(t *testing.T) {
	makeContract := func() Contract {
		kind := "custom"
		c := ContractFor("t", "a", []Requirement{{Node: "n", Provider: "p", Nodes: []string{"n", "r"}, Methods: []string{"oauth2"}, OAuthType: &kind}})
		c.Providers[0].Artifact = "v1"
		c.Providers[0].Clients[0] = NewClient("workspace", "id", "cipher")
		return c
	}
	previous, c := makeContract(), makeContract()
	c.Requirements[0].Title = "Rename"
	trusted := func(id string) bool { return id == "v2" }
	if !c.Compatible(previous, nil) {
		t.Fatal("title invalidated grant")
	}
	c.Providers[0].Artifact = "v2"
	if c.Compatible(previous, nil) || !c.Compatible(previous, trusted) || previous.Providers[0].Artifact != "v1" {
		t.Fatal("artifact trust")
	}
	for _, change := range []func(*Contract){
		func(c *Contract) { c.App = "other" },
		func(c *Contract) { c.Tenant = "other" },
		func(c *Contract) { c.Requirements[0].Nodes = []string{"n"} },
		func(c *Contract) { c.Requirements[0].Purpose = "different" },
		func(c *Contract) { c.Providers[0].Clients[0] = NewClient("workspace", "id", "rotated") },
		func(c *Contract) { c.Providers[0].Clients[0] = NewClient("workspace", "", "") },
		func(c *Contract) { c.Providers[0].Clients[0] = NewClient("platform", "id", "cipher") },
	} {
		current := makeContract()
		change(&current)
		if current.Compatible(previous, trusted) {
			t.Fatal("inherited changed scope", current)
		}
	}
}
