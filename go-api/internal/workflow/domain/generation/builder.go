package generation

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Builder is a snapshot shared by all node builders for a single plan.
// It only carries the model's public identity and installed tool declarations.
type Builder struct {
	Plan                       Plan
	Request                    Request
	Provider, Model, ModelMode string
	Catalogue                  string
	Tools                      []Tool
	Existing                   map[string]Object
	producers                  producers
	sources                    []toolSource
}

func NewBuilder(p Plan, r Request, provider, model, mode, catalogue string, tools []Tool) Builder {
	b := Builder{Plan: p, Request: r, Provider: provider, Model: model, ModelMode: mode, Catalogue: catalogue, Tools: tools, Existing: make(map[string]Object)}
	count := 0
	if r.Current != nil {
		count = len(r.Current.Nodes)
		for _, n := range r.Current.Nodes {
			if id := text(n["id"]); id != "" {
				b.Existing[id] = n
			}
		}
	}
	b.producers = snapshotProducers(p, b.Existing, count)
	if !b.producers.unavailable {
		for _, n := range p.Nodes {
			if n["node_type"] != "tool" {
				continue
			}
			if t, _ := PlannedTool(n, tools); t != nil {
				b.sources = append(b.sources, toolSource{strings.TrimSpace(text(n["id"])), t})
			}
		}
	}
	return b
}

func (b Builder) Keep(n Object) bool {
	return n["action"] == "keep" && b.Existing[text(n["id"])] != nil
}

func (b Builder) Prompts(n Object) (string, string) {
	id, kind := text(n["id"]), text(n["node_type"])
	system := builderHead + cmp.Or(builderSnippets[kind], "- "+kind+": emit the minimum valid config fields.")
	if kind == "code" || kind == "tool" {
		system += builderToolRules
	}
	rules, hints := b.producers.sections(id)
	if rules != "" {
		system += "\n\n" + rules
	}
	var user strings.Builder
	fmt.Fprintf(&user, "# Target node\n\nid=%s, type=%s, label=%s\npurpose=%s\n\n# User instruction\n\n%s\n\n", id, kind, repr(text(n["label"])), text(n["purpose"]), strings.TrimSpace(b.Request.Instruction))
	user.WriteString(b.Request.idealOutput())
	if b.Plan.Mode == "advanced-chat" {
		user.WriteString(chatModeSection)
	} else {
		user.WriteString(workflowModeSection)
	}
	switch kind {
	case "llm", "question-classifier", "parameter-extractor":
		fmt.Fprintf(&user, "# Selected model (copy verbatim)\n\nprovider=%s, name=%s, mode=%s\n\n", b.Provider, b.Model, b.ModelMode)
	case "tool":
		if t, _ := PlannedTool(n, b.Tools); t != nil {
			writeTool(&user, *t)
		} else if strings.TrimSpace(b.Catalogue) != "" {
			user.WriteString(availableToolsHeader + b.Catalogue + "\n\n")
		}
	}
	api, plugins := b.toolContext(id)
	if api != "" && kind == "code" {
		system += "\n\n" + apiCodeRules
	}
	user.WriteString(api)
	user.WriteString(plugins)
	user.WriteString(hints)
	if kind == "start" && len(b.Plan.StartInputs) > 0 {
		user.WriteString("# Start inputs (copy each entry verbatim into start.data.variables)\n\n")
		for _, v := range b.Plan.StartInputs {
			name := strings.TrimSpace(text(v["variable"]))
			if name == "" {
				continue
			}
			fmt.Fprintf(&user, "- variable=%s  label=%s  type=%s\n", repr(name), repr(strings.TrimSpace(text(v["label"]))), repr(strings.TrimSpace(cmp.Or(text(v["type"]), "paragraph"))))
		}
		user.WriteByte('\n')
	}
	if existing := b.Existing[id]; existing != nil {
		data := obj(existing["data"])
		if data == nil {
			data = Object{}
		}
		user.WriteString("# Existing config to preserve unless the instruction changes it\n\n" + compact(data) + "\n\n")
	}
	user.WriteString(b.Plan.outputSection(strings.TrimSpace(id)))
	user.WriteString(b.Plan.contractSection())
	fmt.Fprintf(&user, "# Normalized plan and topology\n\n%s\n\nReturn {\"config\": {...}} for target node %s now.\n", b.Plan.Topology, id)
	return system, user.String()
}

func writeTool(out *strings.Builder, t Tool) {
	out.WriteString("# Selected installed tool\n\nCopy these identity fields EXACTLY; do not switch tools or invent identifiers:\n")
	fmt.Fprintf(out, `{"provider_id":%s,"provider_name":%s,"provider_type":%s,"plugin_id":%s,"plugin_unique_identifier":%s,"tool_name":%s,"tool_label":%s}`, quoted(t.Provider), quoted(t.Provider), quoted(t.Kind), quoted(t.Plugin), quoted(t.Identifier), quoted(t.Name), quoted(cmp.Or(t.Label, t.Name)))
	if desc := oneLine(t.Description); desc != "" {
		out.WriteString("\n\nCapability: " + desc)
	}
	if len(t.Parameters) > 0 {
		out.WriteString("\n\nParameters (form=llm -> tool_parameters; form=form -> tool_configurations):")
		for _, p := range t.Parameters {
			name := strings.TrimSpace(text(p["name"]))
			if name == "" {
				continue
			}
			req := "optional"
			if p["required"] == true {
				req = "required"
			}
			fmt.Fprintf(out, "\n- %s: %s, form=%s, %s", name, cmp.Or(text(p["type"]), "string"), cmp.Or(text(p["form"]), "llm"), req)
			var suffix, options []string
			for _, opt := range objects(p["options"]) {
				v := opt["value"]
				s := fmt.Sprint(v)
				switch v {
				case nil:
					s = "None"
				case true:
					s = "True"
				case false:
					s = "False"
				}
				options = append(options, s)
			}
			if len(options) > 0 {
				suffix = append(suffix, "options="+compact(options))
			}
			if p["default"] != nil && p["type"] != "secret-input" {
				suffix = append(suffix, "default="+compact(p["default"]))
			}
			if detail := []rune(oneLine(text(p["llm_description"]))); len(detail) > 0 {
				suffix = append(suffix, string(detail[:min(len(detail), 160)]))
			}
			if len(suffix) > 0 {
				out.WriteString(" — " + strings.Join(suffix, "; "))
			}
		}
	}
	if len(t.Input) != 0 {
		schema, _ := pyjson.Ordered(string(t.Input), "")
		out.WriteString("\n\nDeclared MCP input schema:\n" + schema)
	}
	out.WriteString("\n\nUse upstream variables for required LLM parameters whenever possible. Keep declared defaults for form parameters and omit undeclared parameter names.\n")
}

func oneLine(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\n", " ")) }
