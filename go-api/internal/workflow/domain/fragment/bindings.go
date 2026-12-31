package fragment

import (
	"cmp"
	"maps"
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

type EditorOptions struct {
	Model     Model
	Chat      bool
	Available []string
	Catalog   Catalog
	Tool      func(Operation) (Object, error)
}

func (o EditorOptions) model() Object {
	return Object{"provider": o.Model.Provider, "name": o.Model.Name, "mode": "chat", "completion_params": Object{}}
}

var selectorPart = regexp.MustCompile(`^[\pL\pN_-]+$`)

func validSelector(path []string) bool {
	if len(path) < 2 || len(path) > 8 {
		return false
	}
	for _, s := range path {
		if !selectorPart.MatchString(s) {
			return false
		}
	}
	return true
}

type bindings struct {
	names     []string
	values    map[string]string
	selectors map[string][]string
	variables []any
}

func bindInputs(inputs []Input) (bindings, error) {
	b := bindings{values: map[string]string{}, selectors: map[string][]string{}, variables: []any{}}
	for _, v := range inputs {
		literal := strings.TrimSpace(v.Value)
		exact := v.Source == "" && literal != "" && tokenPattern.FindString(literal) == literal
		if _, exists := b.values[v.Name]; v.Name == "" || exists || strings.Contains(v.Value, "{{") && !exact || v.Source != "" && v.Value != "" {
			return bindings{}, errtext.New("Use distinct input names and either a literal or a selector.")
		}
		b.names = append(b.names, v.Name)
		if v.Source == "" && !exact {
			b.values[v.Name] = v.Value
			continue
		}
		path := append([]string{v.Source}, strings.Split(v.Output, ".")...)
		if exact {
			path = strings.Split(literal[3:len(literal)-3], ".")
		}
		if !validSelector(path) {
			return bindings{}, errtext.New("Use source=node and output=field or structured_output.field.")
		}
		b.variables = append(b.variables, Object{"variable": v.Name, "value_selector": arrayOf(path...)})
		b.selectors[v.Name] = path
		b.values[v.Name] = formatToken(path)
	}
	return b, nil
}

var placeholder = regexp.MustCompile(`\{\{(.*?)\}\}`)

func (b bindings) render(prompt string, llm bool) (string, error) {
	remaining := maps.Clone(b.values)
	var err error
	body := placeholder.ReplaceAllStringFunc(prompt, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-2])
		if value, ok := b.values[name]; ok {
			delete(remaining, name)
			return value
		}
		if tokenPattern.FindString(match) != match {
			err = errtext.New("Use a declared input or {{#node.output#}}.")
			return ""
		}
		for k, v := range b.values {
			if v == match {
				delete(remaining, k)
			}
		}
		return match
	})
	if err != nil {
		return "", err
	}
	if strings.Contains(tokenPattern.ReplaceAllString(body, ""), "{{") {
		if llm {
			return "", errtext.New("Malformed prompt selector.")
		}
		return "", errtext.New("Malformed answer selector.")
	}
	lines := []string{}
	if body != "" {
		lines = append(lines, body)
	}
	for _, name := range b.names {
		if value, ok := remaining[name]; ok {
			if llm {
				value = name + ": " + value
			}
			if value != "" {
				lines = append(lines, value)
			}
		}
	}
	return strings.Join(lines, "\n"), nil
}

func (o EditorOptions) shorthand(op Operation) (Object, error) {
	b, err := bindInputs(op.Inputs)
	if err != nil {
		return nil, err
	}
	fields := Object{}
	required := []any{}
	for _, f := range op.Fields {
		if _, found := fields[f.Name]; found || f.Name == "__proto__" {
			return nil, errtext.New("Duplicate or reserved output field.")
		}
		fields[f.Name] = Object{"type": f.Type}
		required = append(required, f.Name)
	}
	switch op.Kind {
	case "llm":
		for _, f := range op.Fields {
			switch f.Type {
			case "string", "number", "integer", "boolean":
			default:
				return nil, errtext.New("LLM fields must be scalar.")
			}
		}
		prompt, err := b.render(op.Prompt, true)
		if err != nil {
			return nil, err
		}
		model := o.model()
		if selected, ok := op.Config["model"]; ok {
			if obj(selected) == nil {
				return nil, errtext.New("Expected a model selection.")
			}
			maps.Copy(model, obj(selected))
		}
		data := Object{"model": model, "prompt_template": []any{Object{"role": "user", "text": prompt}}, "structured_output_enabled": len(fields) > 0}
		if len(fields) > 0 {
			data["structured_output"] = Object{"schema": Object{"type": "object", "properties": fields, "required": required, "additionalProperties": false}}
		}
		return data, nil
	case "tool":
		if o.Tool == nil {
			return nil, errtext.New("Unknown tool identity. Use search_tools first.")
		}
		settings, err := o.Tool(op)
		if err != nil {
			return nil, err
		}
		return b.tool(obj(cloneValue(settings)))
	case "fail":
		var code strings.Builder
		code.WriteString("def main():\n    raise ValueError(")
		pyjson.Quote(&code, cmp.Or(op.Prompt, "Rejected"))
		code.WriteByte(')')
		return Object{"code_language": "python3", "variables": []any{}, "outputs": Object{"result": Object{"type": "string", "children": nil}}, "code": code.String()}, nil
	case "answer":
		answer, err := b.render(op.Prompt, false)
		if err != nil {
			return nil, err
		}
		if answer == "" {
			return nil, errtext.New("Answer output requires a binding or prompt text.")
		}
		return Object{"answer": answer}, nil
	}
	if len(b.variables) != len(b.names) {
		var literals []string
		for _, name := range b.names {
			if b.selectors[name] == nil {
				literals = append(literals, name)
			}
		}
		return nil, errtext.Errorf("Use variable bindings (source + output) instead of literals for %s inputs: %s. Put constant strings inside code or a template-transform node.", op.Kind, strings.Join(literals, ", "))
	}
	if op.Kind == "code" {
		for _, v := range fields {
			obj(v)["children"] = nil
		}
		return Object{"variables": b.variables, "code_language": "python3", "code": op.Code, "outputs": fields}, nil
	}
	if len(b.variables) == 0 {
		return nil, errtext.New(`End output requires a binding in inputs, e.g. [{"name":"result","source":"<node_id>","output":"text"}].`)
	}
	return Object{"outputs": b.variables}, nil
}
