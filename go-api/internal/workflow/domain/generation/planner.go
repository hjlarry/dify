package generation

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type Request struct {
	Mode, Instruction, IdealOutput string
	Current                        *Graph
}

func (r Request) PlannerPrompt(tools string) string {
	mode := r.Mode
	if mode == "auto" {
		mode = "auto (choose workflow or advanced-chat)"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# Mode\n\n%s\n\n# User instruction\n\n%s\n\n", mode, strings.TrimSpace(r.Instruction))
	if g := r.Current; g != nil {
		nodes := make([]string, 0, len(g.Nodes))
		for _, n := range g.Nodes {
			data := obj(n["data"])
			nodes = append(nodes, fmt.Sprintf("- id=%s type=%s title=%s", repr(text(n["id"])), repr(text(data["type"])), repr(text(data["title"]))))
		}
		edges := make([]string, 0, len(g.Edges))
		for _, e := range g.Edges {
			line := "- " + text(e["source"]) + " -> " + text(e["target"])
			if h := text(e["sourceHandle"]); h != "" && h != "source" {
				line += " (source_handle=" + repr(h) + ")"
			}
			edges = append(edges, line)
		}
		out.WriteString(existingGraphHeader)
		fmt.Fprintf(&out, "Current nodes:\n%s\n\nCurrent edges:\n%s\n\n", cmp.Or(strings.Join(nodes, "\n"), "(none)"), cmp.Or(strings.Join(edges, "\n"), "(none)"))
	}
	out.WriteString(r.idealOutput())
	if strings.TrimSpace(tools) != "" {
		out.WriteString(plannerToolsHeader + tools + "\n\n")
	}
	out.WriteString("Return the JSON plan now.\n")
	return out.String()
}

func (r Request) idealOutput() string {
	if strings.TrimSpace(r.IdealOutput) == "" {
		return ""
	}
	return "# Ideal output\n\n" + r.IdealOutput + "\n\n"
}

func number(raw any) (float64, bool) {
	switch x := raw.(type) {
	case int:
		return float64(x), true
	case float64:
		return x, true
	case json.Number:
		n, err := x.Float64()
		return n, err == nil
	}
	return 0, false
}

// Only a missing planner budget is inferred. A caller-supplied setting
// belongs to the user and must not be clamped to the planning default.
func PlannerParameters(params, schema Object) Object {
	out := Object{}
	maps.Copy(out, params)
	t, exists := out["temperature"]
	if n, ok := number(t); !exists || ok && n > 0.5 {
		out["temperature"] = 0.2
	}
	if _, ok := out["max_tokens"]; !ok {
		budget := 16384
		for _, field := range objects(schema["parameter_rules"]) {
			if field["name"] == "max_tokens" {
				if n, ok := number(field["max"]); ok && n >= 1 && n < float64(budget) {
					budget = int(n)
				}
				break
			}
		}
		out["max_tokens"] = budget
	}
	return out
}

func (e Issue) Correction(stage string) string {
	b, _ := json.Marshal(struct {
		Instruction string `json:"instruction"`
		Stage       string `json:"stage"`
		Code        string `json:"code"`
		Detail      string `json:"detail"`
	}{CorrectionHint, stage, e.Code, e.Detail})
	return pyjson.Format(b, true)
}
