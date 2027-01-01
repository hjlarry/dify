package nodes

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// DebugInput maps a local editor field (also accepted with the node prefix)
// to a selector the node actually reads. Never accept arbitrary pool keys.
type DebugInput struct {
	Path              engine.Selector
	Key, Local        string
	Required, AgentV2 bool
}

func DebugInputs(plan *engine.Plan) []DebugInput {
	var out []DebugInput
	internal := map[string]bool{}
	for _, id := range plan.Namespaces() {
		internal[id] = true
	}
	var visit func(*engine.Plan, string)
	visit = func(p *engine.Plan, prefix string) {
		for _, id := range p.NodeIDs() {
			n, _ := p.Node(id)
			aliases := map[string]bool{}
			add := func(path engine.Selector, alias string, required bool) {
				if len(path) < 2 || internal[path[0]] {
					return
				}
				dotted := strings.Join(path, ".")
				if alias == "" {
					alias = "#" + dotted + "#"
				}
				if aliases[dotted] && alias == "#"+dotted+"#" {
					return
				}
				aliases[dotted] = true
				key := prefix + id + "." + alias
				_, local, _ := strings.Cut(key, ".")
				out = append(out, DebugInput{Path: path, Key: key, Local: local, Required: required, AgentV2: n.Type == "agent" && n.Version == "2"})
			}
			from := func(raw any, name string, required bool) {
				if path, err := asSelector(raw); err == nil {
					add(path, name, required)
				}
			}
			data := n.Data()
			switch n.Type {
			case "llm":
				if data["memory"] != nil {
					add(engine.Selector{"sys", "query"}, "", true)
				}
				if conf, _ := data["context"].(engine.Fields); conf["enabled"] == true {
					from(conf["variable_selector"], "#context#", true)
				}
				if vision, _ := data["vision"].(engine.Fields); vision["enabled"] == true {
					conf, _ := vision["configs"].(engine.Fields)
					from(conf["variable_selector"], "#files#", true)
				}
				fallthrough
			case "code", "template-transform":
				variables, _ := data["variables"].([]any)
				for _, v := range variables {
					cfg, _ := v.(engine.Fields)
					name, _ := cfg["variable"].(string)
					from(cfg["value_selector"], name, true)
				}
			case "human-input":
				content, _ := data["form_content"].(string)
				for _, part := range engine.ParseTemplate(content) {
					add(part.Selector, "", true)
				}
				inputs, _ := data["inputs"].([]any)
				for _, item := range inputs {
					field, _ := item.(engine.Fields)
					for _, key := range []string{"default", "option_source"} {
						source, _ := field[key].(engine.Fields)
						if source["type"] == "variable" {
							from(source["selector"], "", true)
						}
					}
				}
			case "iteration":
				from(data["iterator_selector"], "input_selector", true)
			case "loop":
				variables, _ := data["loop_variables"].([]any)
				for _, v := range variables {
					cfg, _ := v.(engine.Fields)
					if cfg["value_type"] == "variable" {
						label, _ := cfg["label"].(string)
						from(cfg["value"], label, true)
					}
				}
			case "document-extractor":
				from(data["variable_selector"], "files", true)
			case "list-operator":
				from(data["variable"], "", true)
			case "parameter-extractor":
				from(data["query"], "query", true)
			case "question-classifier", "knowledge-retrieval", "knowledge-retrieval-v2":
				from(data["query_variable_selector"], "query", true)
				from(data["query_attachment_selector"], "queryAttachment", true)
			}
			for _, path := range n.Selectors() {
				// The compiler also finds optional selectors (e.g. an End
				// output on a branch that was never executed).
				add(path, "", n.Type == "answer" || n.Type == "if-else" || n.Type == "http-request")
			}
			if child, err := n.Child(); err == nil {
				visit(child, prefix+id+".")
			}
		}
	}
	visit(plan, "")
	slices.SortStableFunc(out, func(a, b DebugInput) int { return cmp.Compare(len(a.Path), len(b.Path)) })
	return out
}

// Earlier Agent V2 editors submit dotted names for declared selectors.
func (d DebugInput) agentAliases() []string {
	if !d.AgentV2 {
		return nil
	}
	dotted := strings.Join(d.Path, ".")
	node, _, _ := strings.Cut(d.Key, ".")
	return []string{node + "." + dotted, dotted, node + ".metadata_filter." + dotted, "metadata_filter." + dotted}
}

func (d DebugInput) lookup(inputs engine.Fields) (any, bool) {
	keys := []string{d.Key, d.Local, "#" + strings.Join(d.Path, ".") + "#"}
	for _, key := range append(keys, d.agentAliases()...) {
		if v, ok := inputs[key]; ok {
			return v, true
		}
	}
	return nil, false
}

// ApplyDebugInputs overlays explicit fields on preloaded values. Parent
// selectors are visited first so nested patches retain their siblings.
func ApplyDebugInputs(ctx context.Context, pool *engine.Pool, bindings []DebugInput, inputs engine.Fields, resolve InputFileResolver) error {
	for _, d := range bindings {
		raw, ok := d.lookup(inputs)
		if !ok {
			if _, found := pool.Get(d.Path); !found && d.Required {
				return errtext.Errorf("Variable key %s not found in user inputs.", d.Key)
			}
			continue
		}
		if d.Path[0] == "env" || raw == nil && !d.AgentV2 {
			continue
		}
		value, err := debugInputValue(ctx, raw, resolve)
		if err != nil {
			return err
		}
		root := d.Path[:2]
		if len(d.Path) > 2 {
			previous, _ := pool.Get(root)
			object, _ := previous.Raw().(engine.Fields)
			if object == nil {
				object = engine.Fields{}
			}
			at := object
			for _, part := range d.Path[2 : len(d.Path)-1] {
				child, _ := at[part].(engine.Fields)
				if child == nil {
					child = engine.Fields{}
					at[part] = child
				}
				at = child
			}
			at[d.Path[len(d.Path)-1]] = value
			value = object
		}
		variable, _ := pool.Variable(root)
		variable.Selector = root
		variable.Value, err = engine.NewValue(value)
		if err != nil {
			return err
		}
		if _, err = pool.Apply(variable); err != nil {
			return err
		}
	}
	return nil
}

func debugInputValue(ctx context.Context, raw any, resolve InputFileResolver) (any, error) {
	isFile := func(item any) bool {
		obj, _ := item.(engine.Fields)
		return obj["type"] != nil && obj["transfer_method"] != nil
	}
	if isFile(raw) {
		return resolve(ctx, raw.(engine.Fields), false)
	}
	items, _ := raw.([]any)
	if len(items) == 0 || slices.ContainsFunc(items, func(v any) bool { return !isFile(v) }) {
		return raw, nil
	}
	files := make([]any, len(items))
	for i, item := range items {
		f, err := resolve(ctx, item.(engine.Fields), false)
		if err != nil {
			return nil, err
		}
		files[i] = f
	}
	return files, nil
}

func ParseDraftEdit(ctx context.Context, kind engine.Kind, raw any, resolve InputFileResolver) (engine.Value, error) {
	if kind == engine.FileKind || kind == engine.ArrayFile {
		value, err := debugInputValue(ctx, raw, resolve)
		if err != nil {
			return engine.Value{}, err
		}
		raw = value
	}
	return engine.Typed(kind, raw)
}

// StrictDebugInputs implements the OpenAPI single-step contract. The Console
// may also send fields for unselected nodes, which it historically ignores.
func StrictDebugInputs(bindings []DebugInput, inputs engine.Fields) (engine.Fields, error) {
	accepted, readable := map[string]bool{}, map[string]bool{}
	normalized := maps.Clone(inputs)
	for _, d := range bindings {
		if len(d.Path) > 0 && d.Path[0] == "env" {
			continue
		}
		accepted[d.Key] = true
		if d.Local != "" {
			readable[d.Local] = true
		}
		_, full := inputs[d.Key]
		_, local := inputs[d.Local]
		for _, alias := range d.agentAliases() {
			if value, ok := inputs[alias]; ok && !full && !local {
				normalized[d.Key] = value
				full = true
			}
			delete(normalized, alias)
		}
	}
	var unread []string
	for k := range normalized {
		if !accepted[k] && !readable[k] {
			unread = append(unread, k)
		}
	}
	if len(unread) > 0 {
		slices.Sort(unread)
		return nil, errtext.Errorf("The node does not read inputs %s. It reads: %s", debugKeys(unread), debugKeys(slices.Sorted(maps.Keys(readable))))
	}
	return normalized, nil
}

func debugKeys(keys []string) string {
	quoted := make([]string, len(keys))
	for i, k := range keys {
		s := strconv.Quote(k)
		if strings.Contains(k, "'") && !strings.Contains(k, "\"") {
			quoted[i] = s
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`), "'", "\\'") + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
