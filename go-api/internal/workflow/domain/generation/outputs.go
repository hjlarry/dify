package generation

import (
	"cmp"
	"strings"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
)

func structured(data Object) Object {
	if data["structured_output_enabled"] != true {
		return nil
	}
	return obj(obj(obj(data["structured_output"])["schema"])["properties"])
}

func simpleCode(data Object) bool {
	return data["type"] == "tool" && data["provider_type"] == "builtin" && cmp.Or(text(data["provider_id"]), text(data["provider_name"])) == "code" && data["tool_name"] == "simple_code"
}

func hasName(rows any, key, name string) bool {
	for _, v := range objects(rows) {
		if v[key] == name {
			return true
		}
	}
	return false
}

func hasKey(o Object, k string) bool { _, ok := o[k]; return ok }

// Declarations describe public runtime roots. Some nodes own only scalar
// roots while others allow selectors below a declared object.
func declares(data Object, variable string) bool {
	root, tail, _ := strings.Cut(variable, ".")
	switch data["type"] {
	case "start":
		for _, v := range objects(data["variables"]) {
			if v["variable"] == root {
				return tail == "" || v["type"] == "file" || v["type"] == "json_object"
			}
		}
	case "llm":
		switch variable {
		case "text", "reasoning_content", "usage", "finish_reason", "files":
			return true
		}
		return root == "structured_output" && len(structured(data)) > 0
	case "agent":
		return app.DeclaresAgentOutput(data, strings.Split(variable, "."))
	case "code":
		return hasKey(obj(data["outputs"]), root)
	case "knowledge-retrieval":
		return root == "result"
	case "parameter-extractor":
		return hasName(data["parameters"], "name", root)
	case "http-request":
		return root == "body" || root == "status_code" || root == "headers" || root == "files"
	case "template-transform", "variable-aggregator", "variable-assigner":
		return root == "output"
	case "tool":
		native := root == "text" || root == "files" || root == "json"
		if nativeAPI(data) {
			return native && tail == ""
		}
		if simpleCode(data) {
			return native && (root != "text" || tail == "")
		}
		properties := obj(obj(data["output_schema"])["properties"])
		return native || len(properties) == 0 || hasKey(properties, root)
	case "iteration":
		return root == "output" || root == "item" || root == "index"
	case "loop":
		return root == "output" || root == "loop_round" || hasKey(obj(data["outputs"]), root) || hasName(data["loop_variables"], "label", root)
	case "question-classifier":
		return root == "class_id" || root == "class_name"
	case "document-extractor":
		return root == "text"
	case "list-operator":
		return root == "result" || root == "first_record" || root == "last_record"
	case "human-input":
		return hasName(data["inputs"], "output_variable_name", root)
	}
	return false
}

func soleName(raw any, key string) string {
	var names []string
	for _, v := range objects(raw) {
		if name, ok := v[key].(string); ok {
			names = append(names, name)
		}
	}
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

func nativeHTTP(data Object) bool {
	v, ok := data["version"]
	return data["type"] == "http-request" && (!ok || v == "1")
}

// Only repair an unresolved reference if the replacement is unambiguous.
// In particular a Code node's own output name is never inferred.
func replacement(data Object, variable string, unique bool) string {
	switch data["type"] {
	case "llm":
		if len(structured(data)) == 0 {
			return "text"
		}
	case "tool":
		if !nativeAPI(data) && !simpleCode(data) && variable == "result" {
			return "text"
		}
	case "http-request":
		if variable == "response" || variable == "http_response_body" && nativeHTTP(data) && unique {
			return "body"
		}
	case "parameter-extractor":
		return soleName(data["parameters"], "name")
	case "human-input":
		return soleName(data["inputs"], "output_variable_name")
	case "knowledge-retrieval":
		return "result"
	case "template-transform", "variable-aggregator", "variable-assigner":
		return "output"
	case "document-extractor":
		return "text"
	}
	return ""
}
