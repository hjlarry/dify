package domain

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// These are pre-validation input conversions only. The release diff, file
// export and persisted workflow must see the original node data.
func diagnosticData(raw map[string]any) map[string]any {
	data := editorData(raw)
	switch data["type"] {
	case "http-request":
		if auth := obj(data["authorization"]); auth["type"] == "no-auth" {
			auth = maps.Clone(auth)
			auth["config"] = nil
			data["authorization"] = auth
		}
		if body := obj(data["body"]); body != nil {
			body = maps.Clone(body)
			switch v := body["data"].(type) {
			case nil:
				body["data"] = []any{}
			case string:
				body["data"] = []any{}
				if v != "" {
					body["data"] = []any{map[string]any{"type": "text", "key": "", "value": v}}
				}
			}
			data["body"] = body
		}
	case "tool":
		if params := obj(data["tool_parameters"]); params != nil {
			params = maps.Clone(params)
			maps.DeleteFunc(params, func(_ string, v any) bool { return obj(v)["value"] == nil })
			data["tool_parameters"] = params
		}
	case "knowledge-retrieval-v2":
		if filters := obj(raw["metadata_filters"]); filters != nil {
			if aliases, err := knowledge.SpaceFilters(filters); err == nil {
				data["metadata_filters"] = map[string]any(aliases)
			}
		}
	case "llm":
		if prompt := obj(data["prompt_config"]); data["prompt_config"] == nil {
			delete(data, "prompt_config")
		} else if prompt != nil && prompt["jinja2_variables"] == nil {
			prompt = maps.Clone(prompt)
			delete(prompt, "jinja2_variables")
			data["prompt_config"] = prompt
		}
		if vision := obj(data["vision"]); vision != nil && vision["configs"] == nil {
			vision = maps.Clone(vision)
			delete(vision, "configs")
			data["vision"] = vision
		}
	}
	return data
}

func authoringType(data map[string]any) NodeType {
	name := text(data["type"])
	version := "1"
	if v, ok := data["version"]; ok {
		version = graphString(v)
	}
	switch name {
	case "agent":
		if ExternalNode(data) {
			return NodeType{name, "2"}
		}
		if marker := data["agent_node_kind"]; marker != nil && marker != "dify_agent" {
			return NodeType{}
		}
		if data["agent_node_kind"] != "dify_agent" || version != "2" {
			version = "1"
		}
	case "human-input":
		if version == "2" {
			return NodeType{}
		}
	case "assigner":
		if version != "1" {
			version = "2"
		}
	default:
		version = "1"
	}
	return NodeType{name, version}
}

type nodeValidator struct {
	schema *jsonschema.Schema
	order  map[string]int
}

// Property order is part of the diagnostic contract. JSON Schema itself
// treats the property set as unordered, unlike the 1.21.1 editor.
func compileNodeValidator(source json.RawMessage) nodeValidator {
	const resource = "urn:dify:node"
	var schema map[string]any
	if err := json.Unmarshal(source, &schema); err != nil {
		panic(err)
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(jsonschema.SchemeURLLoader{})
	if err := compiler.AddResource(resource, schema); err != nil {
		panic(err)
	}
	compiled, err := compiler.Compile(resource)
	if err != nil {
		panic(err)
	}
	var raw struct{ Properties json.RawMessage }
	if err := json.Unmarshal(source, &raw); err != nil {
		panic(err)
	}
	d := json.NewDecoder(bytes.NewReader(raw.Properties))
	if _, err = d.Token(); err != nil {
		panic(err)
	}
	order := map[string]int{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			panic(err)
		}
		order[key.(string)] = len(order)
		var value json.RawMessage
		if err = d.Decode(&value); err != nil {
			panic(err)
		}
	}
	return nodeValidator{compiled, order}
}

var nodeValidators = func() map[NodeType]func() nodeValidator {
	out := map[NodeType]func() nodeValidator{}
	for name, versions := range nodeSchemas {
		for version, schema := range versions {
			out[NodeType{name, version}] = sync.OnceValue(func() nodeValidator { return compileNodeValidator(schema) })
		}
	}
	return out
}()

var externalNodeValidator = sync.OnceValue(func() nodeValidator { return compileNodeValidator(externalNodeSchema) })

func nodeIssues(id string, data map[string]any) []GraphIssue {
	factory := nodeValidators[authoringType(data)]
	if ExternalNode(data) {
		factory = externalNodeValidator
		if _, err := ParseExternalJob(data); err != nil {
			return []GraphIssue{graphIssue("node_data_invalid", id, "Invalid external Agent task or output configuration.", dataLoc(id)...)}
		}
	}
	if factory == nil {
		typ := ""
		if value, ok := data["type"]; ok {
			typ = graphString(value)
		}
		return []GraphIssue{graphIssue("unknown_node_type", id, "Unknown node type "+graphLiteral(typ), dataLoc(id, "type")...)}
	}
	validator := factory()
	err := validator.schema.Validate(data)
	if err == nil {
		return nil
	}
	var failure *jsonschema.ValidationError
	if !errors.As(err, &failure) {
		return []GraphIssue{graphIssue("node_data_invalid", id, "Invalid node data", dataLoc(id)...)}
	}
	var issues []GraphIssue
	var overLimit [][]any
	var walk func(*jsonschema.ValidationError)
	walk = func(v *jsonschema.ValidationError) {
		if len(v.Causes) > 0 {
			for _, c := range v.Causes {
				walk(c)
			}
			return
		}
		path := issuePath(v, data)
		add := func(message string, more ...any) {
			issues = append(issues, graphIssue("node_data_invalid", id, message, dataLoc(id, append(slices.Clone(path), more...)...)...))
		}
		switch problem := v.ErrorKind.(type) {
		case *kind.Required:
			for _, name := range problem.Missing {
				add("Field required", name)
			}
		case *kind.AdditionalProperties:
			for _, name := range slices.Sorted(slices.Values(problem.Properties)) {
				add("Extra inputs are not permitted", name)
			}
		case *kind.Type:
			if msg := nodeTypeError(v, problem); msg != "" {
				add(msg)
			}
		case *kind.Enum:
			add(nodeChoices(problem.Want, v.SchemaURL))
		case *kind.Const:
			add("Input should be " + graphLiteral(problem.Want))
		case *kind.MaxItems:
			overLimit = append(overLimit, dataLoc(id, path...))
			add(fmt.Sprintf("List should have at most %d items after validation, not %d", problem.Want, problem.Got))
		case *kind.MaxLength:
			add(fmt.Sprintf("String should have at most %d characters", problem.Want))
		case *kind.MinLength:
			unit := "characters"
			if problem.Want == 1 {
				unit = "character"
			}
			add(fmt.Sprintf("String should have at least %d %s", problem.Want, unit))
		default:
			add("Invalid value")
		}
	}
	walk(failure)
	for _, prefix := range overLimit {
		issues = slices.DeleteFunc(issues, func(i GraphIssue) bool { return len(i.Loc) > len(prefix) && slices.Equal(i.Loc[:len(prefix)], prefix) })
	}
	slices.SortStableFunc(issues, func(a, b GraphIssue) int {
		if len(a.Loc) < 4 || len(b.Loc) < 4 {
			return cmp.Compare(len(a.Loc), len(b.Loc))
		}
		return cmp.Compare(validator.order[text(a.Loc[3])], validator.order[text(b.Loc[3])])
	})
	return issues
}

func issuePath(v *jsonschema.ValidationError, data map[string]any) []any {
	var cur any = data
	var loc []any
	for i, name := range v.InstanceLocation {
		if rows, ok := cur.([]any); ok {
			index, err := strconv.Atoi(name)
			if err == nil && index >= 0 && index < len(rows) {
				loc = append(loc, index)
				cur = rows[index]
				continue
			}
		}
		loc = append(loc, name)
		cur = obj(cur)[name]
		if i == 0 && data["type"] == "llm" && name == "prompt_template" {
			// This field is a union. Both alternatives appear in the original
			// validation error, and each has its own path component.
			label := "json-or-python[json=list[LLMNodeChatModelMessage],python=chain[is-instance[Sequence],function-wrap[sequence_validator()]]]"
			if strings.Contains(v.SchemaURL, "LLMNodeCompletionModelPromptTemplate") {
				label = "LLMNodeCompletionModelPromptTemplate"
			}
			loc = append(loc, label)
		}
	}
	return loc
}

func nodeTypeError(v *jsonschema.ValidationError, problem *kind.Type) string {
	want := problem.Want[0]
	switch want {
	case "null":
		// Optional fields validate against the non-null alternative.
		return ""
	case "object":
		if _, name, ok := strings.Cut(v.SchemaURL, "#/$defs/"); ok && !strings.Contains(name, "/") {
			return "Input should be a valid dictionary or instance of " + name
		}
		return "Input should be a valid dictionary"
	case "array":
		if strings.HasSuffix(v.SchemaURL, "/value_selector") || strings.HasSuffix(v.SchemaURL, "/variables") || strings.HasSuffix(v.SchemaURL, "/prompt_template/anyOf/0") {
			if problem.Got == "string" {
				return "'str' instances are not allowed as a Sequence value"
			}
			return "Input should be an instance of Sequence"
		}
		return "Input should be a valid list"
	case "integer":
		return "Input should be a valid integer"
	}
	return "Input should be a valid " + want
}

func nodeChoices(allowed []any, url string) string {
	values := make([]string, len(allowed))
	for i, v := range allowed {
		values[i] = graphLiteral(v)
		if strings.HasSuffix(url, "/code_language") {
			values[i] = "<CodeLanguage." + strings.ToUpper(text(v)) + ": " + values[i] + ">"
		}
	}
	if len(values) < 2 {
		return "Input should be " + strings.Join(values, "")
	}
	return "Input should be " + strings.Join(values[:len(values)-1], ", ") + " or " + values[len(values)-1]
}
