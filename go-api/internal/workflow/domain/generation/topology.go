package generation

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// A valid reply keeps the original key order for the next model call.
// Go maps alone would reorder the plan independently of the planner.
type Reply struct {
	Data   Object
	source string
}

func (reply Reply) Plan(mode string) (Plan, *Issue) {
	p, e := ParsePlan(mode, reply.Data)
	if e != nil {
		return p, e
	}
	var raw struct {
		Nodes     json.RawMessage
		Edges     json.RawMessage
		Start     []json.RawMessage `json:"start_inputs"`
		Outputs   json.RawMessage   `json:"node_outputs"`
		Contracts json.RawMessage   `json:"node_output_contracts"`
	}
	if json.Unmarshal([]byte(reply.source), &raw) == nil {
		p.outputOrder = propertyOrder(raw.Outputs)
		p.contractOrder = propertyOrder(raw.Contracts)
		var inputs []json.RawMessage
		for _, v := range raw.Start {
			var field struct{ Variable string }
			if json.Unmarshal(v, &field) == nil && strings.TrimSpace(field.Variable) != "" {
				inputs = append(inputs, v)
			}
		}
		p.Topology = p.topology(raw.Nodes, raw.Edges, inputs)
	} else {
		p.Topology = p.topology(p.Nodes, p.Edges, p.StartInputs)
	}
	return p, nil
}

func propertyOrder(raw []byte) []string {
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	var keys []string
	for d.More() {
		name, err := d.Token()
		if err != nil {
			return nil
		}
		var skip json.RawMessage
		if d.Decode(&skip) != nil {
			return nil
		}
		keys = append(keys, strings.TrimSpace(name.(string)))
	}
	return keys
}

func compact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	ordered, _ := pyjson.Ordered(string(b), "")
	var buf bytes.Buffer
	if json.Compact(&buf, []byte(ordered)) != nil {
		return "null"
	}
	return buf.String()
}

func (p Plan) topology(nodes, edges, inputs any) string {
	wire := `{"nodes":` + compact(nodes) + `,"edges":` + compact(edges)
	if len(p.StartInputs) > 0 {
		wire += `,"start_inputs":` + compact(inputs)
	}
	var ids []string
	for _, n := range p.Nodes {
		if n["node_type"] == "variable-aggregator" {
			ids = append(ids, text(n["id"]))
		}
	}
	if len(ids) > 0 {
		wire += `,"native_variable_aggregator_contract":{"node_ids":` + compact(ids) + `,"rules":` + quoted(aggregatorOutputRules) + `}`
	}
	return wire + "}"
}

func quotedNames(names []string, prefix string) string {
	list := make([]string, len(names))
	for i, name := range names {
		list[i] = repr(prefix + name)
	}
	return strings.Join(list, ", ")
}

func (p Plan) outputSection(target string) string {
	var lines []string
	if own := p.Outputs[target]; len(own) > 0 {
		lines = append(lines, ownOutputPrefix+quotedNames(own, "")+ownOutputSuffix)
	}
	order := p.outputOrder
	if len(order) == 0 {
		order = slices.Sorted(maps.Keys(p.Outputs))
	}
	other := false
	for _, id := range order {
		names := p.Outputs[id]
		if id == target || len(names) == 0 {
			continue
		}
		if !other {
			lines = append(lines, "These nodes expose exactly the names below — reference no other name on them:")
			other = true
		}
		if p.nodeTypes[id] == "llm" {
			lines = append(lines, "- "+id+" (llm structured output): "+quotedNames(names, "structured_output."))
		} else {
			lines = append(lines, "- "+id+": "+quotedNames(names, ""))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return outputHeader + strings.Join(lines, "\n") + "\n\n"
}

// Optional meaning and representation hints only apply to declared
// outputs of changed nodes. Ignore malformed and oversized hints.
func (p Plan) contractSection() string {
	eligible := map[string]bool{}
	for _, n := range p.Nodes {
		eligible[text(n["id"])] = n["action"] != "keep"
	}
	order := p.contractOrder
	if len(order) == 0 {
		order = slices.Sorted(maps.Keys(p.Contracts))
	}
	var lines []string
	producers := 0
	for _, id := range order {
		if !eligible[id] || producers >= 10 {
			continue
		}
		fields := obj(p.Contracts[id])
		prefix := id
		if p.nodeTypes[id] == "llm" {
			prefix += ".structured_output"
		}
		count := 0
		for _, name := range p.Outputs[id] {
			item := obj(fields[name])
			meaning := strings.TrimSpace(text(item["meaning"]))
			representation := strings.TrimSpace(text(item["representation"]))
			if meaning == "" || representation == "" || utf8.RuneCountInString(meaning) > 160 || utf8.RuneCountInString(representation) > 240 {
				continue
			}
			lines = append(lines, "- "+prefix+"."+name+": "+compact(Object{"meaning": meaning, "representation": representation}))
			count++
			if count == 6 {
				break
			}
		}
		if count > 0 {
			producers++
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return contractHeader + strings.Join(lines, "\n") + "\n\n"
}
