package fragment

import (
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

// Resolver holds discoveries for this editing session. An arbitrary model
// or package name in the reply cannot extend the available choices.
type Resolver struct {
	Models       map[Model]bool
	Packages     []Dependency
	ExistingType func(string) string
	ParsePython  func(string) (PythonSignature, error)
}

func nativeConfig(kind string) bool { return kind == "node" || kind == "update" }

func (r Resolver) normalize(op Operation) Operation {
	if op.Kind == "update" {
		if op.NodeType == "" && r.ExistingType != nil {
			op.NodeType = r.ExistingType(op.ID)
		}
		if op.NodeType == "input" {
			op.NodeType = "start"
		}
	}
	op.Config = maps.Clone(op.Config)
	if !nativeConfig(op.Kind) {
		return op
	}
	if op.NodeType == "assigner" {
		if items, ok := op.Config["items"].([]any); ok {
			replace := slices.Clone(items)
			for i, raw := range items {
				if item := obj(raw); item["operation"] == "overwrite" {
					item = maps.Clone(item)
					item["operation"] = "over-write"
					replace[i] = item
				}
			}
			op.Config["items"] = replace
		}
	}
	if title, ok := op.Config["title"].(string); ok && utf8.RuneCountInString(title) <= 100 && (op.Title == "" || op.Title == title) {
		op.Title = title
		delete(op.Config, "title")
	}
	if typ, ok := op.Config["type"].(string); ok && (typ == op.NodeType || typ == nodeTypes[op.NodeType].Type) {
		delete(op.Config, "type")
	}
	if enabled, ok := op.Config["structured_output_enabled"].(bool); ok && op.NodeType == "llm" {
		delete(op.Config, "structured_output_enabled")
		defaults(op.Config, Object{"structured_output_switch_on": enabled})
	}
	return op
}

func (r Resolver) checkModel(op Operation) string {
	raw, exists := op.Config["model"]
	if !exists {
		return ""
	}
	model := obj(raw)
	if model == nil {
		return "model must be an object."
	}
	_, p := model["provider"]
	_, n := model["name"]
	mode, m := model["mode"]
	if !p && !n && !m {
		return ""
	}
	if !r.Models[Model{text(model["provider"]), text(model["name"])}] || m && mode != "chat" {
		return "call list_models for an exact provider/name pair or ask for clarification."
	}
	copy := maps.Clone(model)
	copy["mode"] = "chat"
	op.Config["model"] = copy
	return ""
}

func validID(s string) bool { return s != "" && utf8.RuneCountInString(s) <= 128 }

func editIssue(op Operation) string {
	switch op.Kind {
	case "bind_alias":
		if !validID(op.Target) || len(op.Config) > 0 || global(op.ID) {
			return "bind_alias requires a fresh alias and an existing target."
		}
	case "move_to_container":
		if op.Parent == "" || len(op.Config) > 0 {
			return "specify a destination parent only."
		}
	case "replace_variable_reference":
		if contracts().validators["replacement"].Validate(op.Config) != nil {
			return "config needs old and new [node, output] selectors."
		}
		old, next := list(op.Config["old"]), list(op.Config["new"])
		if slices.Equal(old, next) || slices.ContainsFunc(append(slices.Clone(old), next...), func(raw any) bool { return !validID(text(raw)) }) {
			return "expected distinct, nonempty selectors."
		}
	case "add_variable":
		if contracts().validators["variable"].Validate(op.Config) != nil {
			return "add_variable requires scope, name and value_type (secret is disallowed)."
		}
		scope, typ := text(op.Config["scope"]), text(op.Config["value_type"])
		if scope == "environment" && typ != "string" && typ != "number" {
			return "environment variables only support string and number; secret is disallowed."
		}
		if scope != "loop" && op.Config["value_source"] == "variable" {
			return "only loop variables support variable value_source."
		}
		if scope == "loop" && (op.ID == "" || global(op.ID) || op.ID == "rag") {
			return "loop variables require the loop node id or alias."
		}
	default:
		if op.Kind == "link" && op.Parent != "" && len(op.Config) == 1 {
			if collector, ok := op.Config["collect_via"]; ok {
				if !validID(text(collector)) {
					return "collect_via requires an assignment node id."
				}
				return ""
			}
		}
		if len(op.Config) > 0 {
			return "use node or update for native configuration."
		}
	}
	return ""
}

func (r Resolver) Resolve(group []Operation, offset int) (Plan, error) {
	result := emptyPlan()
	if offset+len(group) > MaxOperations {
		return Plan{}, errtext.Errorf("The edit exceeds the %d operation limit.", MaxOperations)
	}
	required := map[string]bool{}
	include := func(d Dependency) {
		if !required[d.Plugin] {
			result.Dependencies = append(result.Dependencies, d)
			required[d.Plugin] = true
		}
	}
	for pos, item := range group {
		op := r.normalize(item)
		index := offset + pos + 1
		fail := func(msg string) (Plan, error) { return Plan{}, fmt.Errorf("Operation %d: %s", index, msg) }
		if op.Kind == "llm" || nativeConfig(op.Kind) && modelNode(op.NodeType) {
			if issue := r.checkModel(op); issue != "" {
				return fail(issue)
			}
		}
		switch {
		case nativeConfig(op.Kind):
			if err := checkSettings(op, index); err != nil {
				return Plan{}, err
			}
		case op.Kind == "llm" && len(op.Config) == 1 && op.Config["model"] != nil:
			check := op
			check.Kind, check.NodeType = "update", "llm"
			if err := checkSettings(check, index); err != nil {
				return Plan{}, err
			}
		default:
			if issue := editIssue(op); issue != "" {
				return fail(issue)
			}
		}
		switch op.Kind {
		case "input":
			if len(op.Fields) == 0 {
				if len(op.Inputs) == 0 {
					return fail("declare start variables in fields.")
				}
				for _, v := range op.Inputs {
					if v.Source != "" || v.Value != "" || !variableName.MatchString(v.Name) {
						return fail("declare start variables in fields.")
					}
					op.Fields = append(op.Fields, Field{Name: v.Name, Type: "string"})
				}
				op.Inputs = []Input{}
			}
		case "install":
			i := slices.IndexFunc(r.Packages, func(d Dependency) bool { return d.Plugin == op.ID })
			if i < 0 {
				return fail("unknown installation request. Search the marketplace first.")
			}
			include(r.Packages[i])
			continue
		case "tool":
			for _, d := range r.Packages {
				if d.Provider != op.Provider {
					continue
				}
				if !slices.ContainsFunc(d.Tools, func(t PackageTool) bool { return t.Name == op.Tool }) {
					return fail("tool name does not match the marketplace declaration.")
				}
				include(d)
			}
		case "code":
			if r.ParsePython == nil {
				return Plan{}, errtext.New("Code validation is unavailable.")
			}
			sig, err := r.ParsePython(op.Code)
			if err != nil {
				return Plan{}, errtext.New("Code validation is unavailable.")
			}
			if msg := sig.issue(op); msg != "" {
				return fail(msg)
			}
		}
		result.Operations = append(result.Operations, op)
	}
	return result, nil
}
