package generation

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// A builder only needs public output roots from its own upstream paths.
// A sibling branch's declarations are not inputs to the current node.
type producers struct {
	parents     map[string][]string
	constants   []constant
	http        []string
	unavailable bool
}

type constant struct {
	ID           string  `json:"node_id"`
	Type         string  `json:"node_type"`
	Version      string  `json:"version"`
	Source       string  `json:"identity_source"`
	Declarations string  `json:"output_declarations,omitempty"`
	Roots        *Object `json:"output_roots,omitempty"`
}

func snapshotProducers(plan Plan, current map[string]Object, count int) producers {
	if len(plan.Nodes) > 512 || count > 512 || count != len(current) || len(plan.Edges) > 1024 || utf8.RuneCountInString(plan.Topology) > 1000000 {
		return producers{unavailable: true}
	}
	p := producers{parents: map[string][]string{}}
	for _, e := range plan.Edges {
		id := text(e["target"])
		p.parents[id] = append(p.parents[id], text(e["source"]))
	}
	for _, n := range plan.Nodes {
		id, kind := text(n["id"]), text(n["node_type"])
		source, version := "planned-schema", "1"
		if node := current[id]; n["action"] == "keep" && node != nil {
			data := obj(node["data"])
			kind, source = text(data["type"]), "retained-config"
			if v, ok := data["version"]; ok {
				version = text(v)
			}
		} else if kind == "assigner" {
			version = "2"
		}
		entry := constant{ID: id, Type: kind, Version: version, Source: source}
		switch {
		case kind == "http-request" && version == "1":
			p.http = append(p.http, id)
			continue
		case kind == "start" && version == "1":
			entry.Declarations = "not_asserted"
		case kind == "template-transform" && version == "1":
			entry.Roots = &Object{"output": "string"}
		case kind == "assigner" && version == "2":
			entry.Roots = &Object{}
		default:
			continue
		}
		p.constants = append(p.constants, entry)
	}
	return p
}

func (p producers) ancestors(id string) map[string]bool {
	seen := map[string]bool{id: true}
	todo := []string{id}
	for len(todo) > 0 {
		child := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, parent := range p.parents[child] {
			if !seen[parent] {
				seen[parent] = true
				todo = append(todo, parent)
			}
		}
	}
	return seen
}

func (p producers) sections(id string) (system, user string) {
	ancestors := p.ancestors(id)
	var ids []string
	var items []constant
	for _, node := range p.http {
		if ancestors[node] {
			ids = append(ids, node)
		}
	}
	for _, v := range p.constants {
		if ancestors[v.ID] {
			items = append(items, v)
		}
	}
	// The two independent sections have separate byte budgets. The user
	// receives HTTP first, while the system instructions use the other order.
	section := func(heading, rules, key string, body any) string {
		if !p.unavailable {
			raw, _ := json.Marshal(body)
			var b bytes.Buffer
			_ = json.Compact(&b, []byte(pyjson.Format(raw, true)))
			msg := heading + b.String() + "\n\n"
			if len(msg)+len(rules) <= 16000 {
				return msg
			}
		}
		return heading + `{"state":"unavailable","` + key + "\":[]}\n\n"
	}
	var rules []string
	var http, constantText string
	if len(items) > 0 || p.unavailable {
		rules = append(rules, constantRules)
		constantText = section(constantHeading, constantRules, "producers", struct {
			State     string     `json:"state"`
			Producers []constant `json:"producers"`
		}{"known", items})
	}
	if len(ids) > 0 || p.unavailable {
		rules = append(rules, httpRules)
		http = section(httpHeading, httpRules, "producer_ids", struct {
			State     string   `json:"state"`
			Contract  string   `json:"contract"`
			Producers []string `json:"producer_ids"`
		}{"known", "native-http-request-v1", ids})
	}
	return strings.Join(rules, "\n\n"), http + constantText
}
