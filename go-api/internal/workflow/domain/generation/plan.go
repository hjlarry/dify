package generation

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Object = map[string]any

type Graph struct {
	Nodes    []Object `json:"nodes"`
	Edges    []Object `json:"edges"`
	Viewport Object   `json:"viewport"`
}

func emptyGraph() Graph {
	return Graph{Nodes: []Object{}, Edges: []Object{}, Viewport: Object{"x": 0, "y": 0, "zoom": 0.7}}
}

type Issue struct {
	Code   string  `json:"code"`
	Detail string  `json:"detail"`
	NodeID *string `json:"node_id"`
}

func (i Issue) Error() string { return i.Detail }

type Result struct {
	Graph   Graph   `json:"graph"`
	Message string  `json:"message"`
	AppName string  `json:"app_name"`
	Icon    string  `json:"icon"`
	Error   string  `json:"error"`
	Errors  []Issue `json:"errors"`
	Mode    *string `json:"mode"`
}

func (r Result) WithErrors(issues ...Issue) Result {
	r.Errors = append([]Issue{}, issues...)
	messages := make([]string, len(issues))
	for i, v := range issues {
		messages[i] = v.Detail
	}
	r.Error = strings.Join(messages, "; ")
	return r
}

func Failed(mode string, issues ...Issue) Result {
	r := Result{Graph: emptyGraph()}
	if mode == "auto" {
		mode = "advanced-chat"
	}
	if mode != "" {
		r.Mode = &mode
	}
	return r.WithErrors(issues...)
}

type Plan struct {
	Title, Description, AppName, Icon, Mode string
	Nodes, Edges, StartInputs               []Object
	Outputs                                 map[string][]string
	Contracts                               Object
	Topology                                string
	nodeTypes                               map[string]string
	outputOrder, contractOrder              []string
}

func text(v any) string      { s, _ := v.(string); return s }
func obj(v any) Object       { o, _ := v.(Object); return o }
func objects(v any) []Object { return provider.ToolObjects(v) }

var thinkOpen = regexp.MustCompile(`(?i)^<think(?:\s[^<>]{0,512})?>`)
var thinkClose = regexp.MustCompile(`(?i)</think>`)

// Leading reasoning may contain plausible JSON. Only the answer is a
// candidate. Do not alter literal tags inside generated code or strings.
func ModelObject(stage, raw string) (Object, *Issue) {
	r, e := DecodeReply(stage, raw)
	return r.Data, e
}

func DecodeReply(stage, raw string) (Reply, *Issue) {
	answer := strings.TrimSpace(raw)
	for thinkOpen.MatchString(answer) {
		closeTag := thinkClose.FindStringIndex(answer)
		if closeTag == nil {
			answer = ""
			break
		}
		answer = strings.TrimSpace(answer[closeTag[1]:])
	}
	value, ok := modelJSON(answer, false)
	if !ok {
		value = answer
	}
	var decoded any
	d := json.NewDecoder(strings.NewReader(value))
	d.UseNumber()
	kind := "str"
	if json.Valid([]byte(value)) && d.Decode(&decoded) == nil {
		if v := obj(decoded); v != nil {
			return Reply{Data: v, source: value}, nil
		}
		kind = jsonType(decoded)
	}
	return Reply{}, &Issue{Code: "INVALID_JSON", Detail: stage + " JSON invalid: Non-object JSON: " + kind}
}

func jsonType(v any) string {
	switch n := v.(type) {
	case Object:
		return "dict"
	case []any:
		return "list"
	case nil:
		return "NoneType"
	case bool:
		return "bool"
	case json.Number:
		if strings.ContainsAny(n.String(), ".Ee") {
			return "float"
		}
		return "int"
	case int, int64:
		return "int"
	case float64:
		return "float"
	default:
		return "str"
	}
}

func selectMode(requested string, raw Object, nodes []Object) string {
	if requested != "auto" {
		return requested
	}
	switch mode := strings.ToLower(strings.TrimSpace(text(raw["mode"]))); mode {
	case "workflow", "advanced-chat":
		return mode
	}
	mode := "advanced-chat"
	for _, node := range nodes {
		switch node["node_type"] {
		case "answer":
			return "advanced-chat"
		case "end":
			mode = "workflow"
		}
	}
	return mode
}

func schemaIssue(stage, detail string) *Issue {
	return &Issue{Code: "INVALID_SCHEMA", Detail: stage + " schema invalid: " + detail}
}

// Planner output describes topology, not executable configuration. Validate
// identities before dispatching any per-node model requests.
func ParsePlan(requested string, raw Object) (Plan, *Issue) {
	nodes, ok := raw["nodes"].([]any)
	if !ok {
		return Plan{}, schemaIssue("Planner", "missing 'nodes' array")
	}
	plan := Plan{Title: text(raw["title"]), Description: text(raw["description"]), AppName: strings.TrimSpace(text(raw["app_name"])), Icon: strings.TrimSpace(text(raw["icon"])), Contracts: obj(raw["node_output_contracts"])}
	ids := map[string]string{}
	for _, entry := range nodes {
		node := obj(entry)
		kind := text(node["node_type"])
		id := text(node["id"])
		switch {
		case kind == "":
			return Plan{}, schemaIssue("Planner", "malformed node entry")
		case kind == "iteration-start" || kind == "loop-start":
			return Plan{}, schemaIssue("Planner", "container start markers are owned by the generator")
		case strings.TrimSpace(id) == "":
			return Plan{}, schemaIssue("Planner", "node missing non-empty id")
		case ids[id] != "":
			return Plan{}, schemaIssue("Planner", "duplicate node id: "+repr(id))
		}
		ids[id] = kind
		plan.Nodes = append(plan.Nodes, node)
	}
	plan.Mode = selectMode(requested, raw, plan.Nodes)
	if len(nodes) == 0 {
		return plan, &Issue{Code: "EMPTY_PLAN", Detail: "Planner returned no nodes"}
	}
	edges, _ := raw["edges"].([]any)
	if len(edges) == 0 {
		return Plan{}, schemaIssue("Planner", "missing non-empty 'edges' array")
	}
	for _, entry := range edges {
		edge := obj(entry)
		if edge == nil {
			return Plan{}, schemaIssue("Planner", "malformed edge entry")
		}
		a, x := edge["source"].(string)
		b, y := edge["target"].(string)
		if !x || !y {
			return Plan{}, schemaIssue("Planner", "edge missing source or target")
		}
		if ids[a] == "" || ids[b] == "" {
			return Plan{}, schemaIssue("Planner", "edge references unknown node")
		}
		plan.Edges = append(plan.Edges, edge)
	}
	for _, input := range objects(raw["start_inputs"]) {
		if strings.TrimSpace(text(input["variable"])) != "" {
			plan.StartInputs = append(plan.StartInputs, input)
		}
	}
	plan.nodeTypes = ids
	plan.Outputs = declaredOutputs(ids, obj(raw["node_outputs"]))
	return plan, nil
}

var outputName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,29}$`)

func declaredOutputs(types map[string]string, values Object) map[string][]string {
	outputs := map[string][]string{}
	for k, v := range values {
		id := strings.TrimSpace(k)
		switch types[id] {
		case "code", "parameter-extractor", "human-input", "llm", "agent", "loop":
		default:
			continue
		}
		names, _ := v.([]any)
		for _, item := range names {
			name := strings.TrimSpace(text(item))
			if outputName.MatchString(name) && !slices.Contains(outputs[id], name) {
				outputs[id] = append(outputs[id], name)
			}
		}
	}
	return outputs
}

// Event projects only the public plan fields. Never send provider settings
// or an unverified configuration to the client in the planning event.
func (p Plan) Event() Object {
	nodes := make([]Object, 0, len(p.Nodes))
	for _, n := range p.Nodes {
		nodes = append(nodes, Object{"label": text(n["label"]), "node_type": text(n["node_type"]), "purpose": text(n["purpose"])})
	}
	inputs := make([]Object, 0, len(p.StartInputs))
	for _, v := range p.StartInputs {
		inputs = append(inputs, Object{"variable": text(v["variable"]), "type": text(v["type"]), "label": text(v["label"])})
	}
	return Object{"event": "plan", "title": p.Title, "description": p.Description, "app_name": p.AppName, "icon": p.Icon, "mode": p.Mode, "nodes": nodes, "start_inputs": inputs}
}

func repr(s string) string {
	quote := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, "\"") {
		quote = "\""
	}
	return quote + strings.NewReplacer("\\", "\\\\", quote, "\\"+quote, "\n", "\\n", "\t", "\\t", "\r", "\\r").Replace(s) + quote
}
