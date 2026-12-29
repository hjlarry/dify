package domain

import (
	"encoding/json"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type NodeChange struct {
	ID     string   `json:"id"`
	Type   string   `json:"type"`
	Title  string   `json:"title"`
	Fields []string `json:"fields"`
}

type WorkflowDiff struct {
	Published       bool         `json:"published"`
	NodesAdded      []NodeChange `json:"nodes_added"`
	NodesRemoved    []NodeChange `json:"nodes_removed"`
	NodesChanged    []NodeChange `json:"nodes_changed"`
	EdgesAdded      []string     `json:"edges_added"`
	EdgesRemoved    []string     `json:"edges_removed"`
	FeaturesChanged bool         `json:"features_changed"`
	EnvAdded        []string     `json:"env_added"`
	EnvRemoved      []string     `json:"env_removed"`
}

func difference(left, right map[string]bool) []string {
	result := []string{}
	for k := range left {
		if !right[k] {
			result = append(result, k)
		}
	}
	slices.Sort(result)
	return result
}

func envNames(vars Variables) map[string]bool {
	names := make(map[string]bool, len(vars))
	for _, v := range vars {
		names[v.Name] = true
	}
	return names
}

func nodeChange(id string, data map[string]any, fields []string) NodeChange {
	field := func(k string) string {
		if v, ok := data[k]; ok {
			return graphString(v)
		}
		return ""
	}
	return NodeChange{ID: id, Type: field("type"), Title: field("title"), Fields: fields}
}

// ChangesSince compares saved definitions without disclosing node, feature or
// environment values. A draft without a release has no prior feature settings.
func (w WorkflowDocument) ChangesSince(published *WorkflowDocument) WorkflowDiff {
	d := WorkflowDiff{Published: published != nil, NodesAdded: []NodeChange{}, NodesRemoved: []NodeChange{}, NodesChanged: []NodeChange{}}
	if published == nil {
		published = &WorkflowDocument{}
	} else {
		d.FeaturesChanged = !maps.EqualFunc(published.Features, w.Features, graphEqual)
	}
	before, after := runnableNodes(published.Graph), runnableNodes(w.Graph)
	for _, id := range slices.Sorted(maps.Keys(before)) {
		if _, ok := after[id]; !ok {
			d.NodesRemoved = append(d.NodesRemoved, nodeChange(id, obj(before[id]), []string{}))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(after)) {
		prev, exists := before[id]
		data := obj(after[id])
		if !exists {
			d.NodesAdded = append(d.NodesAdded, nodeChange(id, data, []string{}))
			continue
		}
		old := obj(prev)
		keys := maps.Clone(old)
		maps.Copy(keys, data)
		var fields []string
		for k := range keys {
			if !graphEqual(old[k], data[k]) {
				fields = append(fields, k)
			}
		}
		if len(fields) > 0 {
			slices.Sort(fields)
			d.NodesChanged = append(d.NodesChanged, nodeChange(id, data, fields))
		}
	}
	oldEdges, newEdges := runnableEdges(published.Graph), runnableEdges(w.Graph)
	d.EdgesAdded, d.EdgesRemoved = difference(newEdges, oldEdges), difference(oldEdges, newEdges)
	oldEnv, newEnv := envNames(published.Environment), envNames(w.Environment)
	d.EnvAdded, d.EnvRemoved = difference(newEnv, oldEnv), difference(oldEnv, newEnv)
	return d
}

func (w WorkflowDocument) SameGraph(graph map[string]any) bool {
	return maps.Equal(runnableEdges(w.Graph), runnableEdges(graph)) && maps.EqualFunc(runnableNodes(w.Graph), runnableNodes(graph), graphEqual)
}

// The saved JSON is decoded with UseNumber. An editor round trip may turn
// a decimal into an integer, but distinct large integer IDs must stay distinct.
func graphEqual(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && maps.EqualFunc(x, y, graphEqual)
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, graphEqual)
	case json.Number:
		y, ok := b.(json.Number)
		return ok && (x == y || graphNumber(x) == graphNumber(y))
	default:
		return reflect.DeepEqual(a, b)
	}
}

func graphNumber(n json.Number) string {
	if n == "-0" {
		return "0"
	}
	if !strings.ContainsAny(string(n), ".eE") {
		return string(n)
	}
	v, err := n.Float64()
	if err != nil {
		return string(n)
	}
	if v == 0 {
		return "0"
	}
	if math.Trunc(v) == v {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}
