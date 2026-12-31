package fragment

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

var nodeTypes = func() map[string]app.NodeType {
	result := map[string]app.NodeType{}
	for _, t := range app.NodeTypes() {
		switch t.Type {
		case "loop-start", "iteration-start", "datasource", "knowledge-index":
			continue
		case "agent":
			result["agent-v2"] = t
			t.Version = "1"
		}
		result[t.Type] = t
	}
	return result
}()

func modelNode(kind string) bool {
	return kind == "llm" || kind == "question-classifier" || kind == "parameter-extractor"
}
func container(kind string) bool { return kind == "loop" || kind == "iteration" }
func entry(kind string) bool     { return kind == "loop-start" || kind == "iteration-start" }
func global(id string) bool      { return id == "sys" || id == "env" || id == "conversation" }
func structural(key string) bool {
	switch key {
	case "id", "type", "version", "start_node_id", "parentId", "iteration_id", "loop_id", "isInIteration", "isInLoop":
		return true
	}
	return false
}
func reserved(key string) bool {
	return structural(key) || key == "title" || key == "credential_id" || key == "plugin_unique_identifier"
}
func editable(t app.NodeType) []string { return slices.DeleteFunc(t.SettingNames(), reserved) }

var safeKind = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var safeField = regexp.MustCompile(`^[a-zA-Z_][\p{L}\p{N}_-]{0,63}$`)

func checkSettings(op Operation, index int) error {
	t, ok := nodeTypes[op.NodeType]
	if !ok {
		const example = `an available editor node type (e.g. "start", "llm", "code", "end", "answer").`
		if op.NodeType == "" {
			return errtext.Errorf("Operation %d: missing node_type for %s. Specify "+example, index, op.Kind)
		}
		typ := op.NodeType
		if !safeKind.MatchString(typ) {
			typ = "<invalid>"
		}
		return errtext.Errorf("Operation %d: unsupported node_type %q. Use "+example, index, typ)
	}
	if op.Kind == "node" && t.Type == "tool" {
		return errtext.Errorf("Operation %d: use kind=tool with the discovered provider and tool.", index)
	}
	fields := editable(t)
	var invalid []string
	for _, name := range slices.Sorted(maps.Keys(op.Config)) {
		if slices.Contains(fields, name) {
			continue
		}
		if !safeField.MatchString(name) {
			name = "<unknown>"
		}
		invalid = append(invalid, name)
		if len(invalid) >= 5 {
			break
		}
	}
	if len(invalid) > 0 {
		return errtext.Errorf("Operation %d (%s %s): unsupported config fields: %s. Put title and id at the operation level. Editable fields: %s.", index, op.Kind, t.Type, strings.Join(invalid, ", "), cmp.Or(strings.Join(fields, ", "), "none"))
	}
	encoded, _ := pyjson.Ordered(jsonText(op.Config), "")
	if utf8.RuneCountInString(encoded) > 24000 {
		return errtext.Errorf("Operation %d: configuration is too large.", index)
	}
	data := Object{"type": t.Type, "title": op.Title}
	maps.Copy(data, op.Config)
	for _, issue := range t.SettingErrors(data) {
		if len(issue.Location) == 0 {
			continue
		}
		field := text(issue.Location[0])
		raw, present := op.Config[field]
		if !present {
			continue
		}
		if op.Kind == "update" && issue.Type == "missing" && len(issue.Location) > 1 && obj(raw) != nil && !slices.ContainsFunc(issue.Location, func(v any) bool { _, ok := v.(int); return ok }) {
			continue
		}
		return errtext.Errorf("Operation %d: invalid %s setting (%s).", index, field, issue.Type)
	}
	return nil
}

var variableName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,63}$`)
