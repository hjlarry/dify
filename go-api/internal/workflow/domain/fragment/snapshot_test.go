package fragment

import (
	"strconv"
	"testing"
)

func TestSnapshot(t *testing.T) {
	c := Canvas{FocusedID: "0", Settings: Object{"desc": "focused"}}
	for i := range 36 {
		id := strconv.Itoa(i)
		parent := ""
		if i > 0 {
			parent = "loop"
			c.Links = append(c.Links, Link{"0", id, "source"})
		}
		c.Nodes = append(c.Nodes, Summary{ID: id, Kind: "llm", Title: "Straße 中文", Parent: parent, Outputs: []string{"text", "usage"}, References: [][]string{{"0", "text"}}})
	}
	s := NewSnapshot(c, true)
	if r := s.Search(" STRASSE ", " LLM ", -1); r["total"] != 36 || r["next_offset"] != 20 || len(r["nodes"].([]Object)) != 20 {
		t.Fatal(r)
	}
	if r := s.Search("中文", "", 20); r["next_offset"] != nil || len(r["nodes"].([]Object)) != 16 {
		t.Fatal(r)
	}
	if r := s.Search("", "", 1<<30); jsonText(r) != `{"next_offset":null,"nodes":[],"total":36}` {
		t.Fatal(r)
	}
	if r := s.Inspect("0", false); obj(r["settings"])["desc"] != "focused" || r["more"] != true || len(r["links"].([]Link)) != 32 {
		t.Fatal(r)
	}
	if s.Inspect("1", true)["settings"] != nil || s.Inspect("no", false)["error"] == nil {
		t.Fatal("focus leaked")
	}
	if r := s.Variables("1", "other"); len(r["variables"].([]Object)) != 3 || r["variables"].([]Object)[0]["selector"].([]string)[0] != "sys" {
		t.Fatal(r)
	}
	if s.Variables("", "loop")["more"] != true || s.Find("0", "text")["more"] != true || s.Find("0", "usage")["more"] != false || s.Validate()["more"] != true {
		t.Fatal("bounds")
	}
}
func TestSnapshotPartialGraph(t *testing.T) {
	s := NewSnapshot(Canvas{
		Nodes: []Summary{{ID: "iter", References: [][]string{{"child", "text"}}}, {ID: "child", Parent: "iter"}, {ID: "c", References: [][]string{{"absent", "x"}, {"child", "x"}, {"sys", "files"}, {"env", "e"}, {"conversation", "name"}, {"rag", "x"}}}},
		Links: []Link{{"absent", "c", "source"}},
	}, false)
	if r := s.Validate(); jsonText(r) != `{"more":false,"snapshot_issues":[{"consumer":"c","producer_outside_snapshot":["absent","x"]},{"child_reference_outside_container":["child","x"],"consumer":"c"}]}` {
		t.Fatal(r)
	}
	if jsonText(s.Variables("", "")) != `{"more":false,"variables":[]}` {
		t.Fatal("workflow included chat variable")
	}
}
