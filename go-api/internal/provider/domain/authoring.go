package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// ToolDeclarations is a tenant-scoped snapshot of cached actions. Raw API
// bundles may include the request URL, so they are never prompt entries.
type ToolDeclarations struct {
	Kind, Provider, Label, Description string
	Actions                            string `json:"-"`
	Authed                             bool
}

// AuthoringTool describes a candidate action. A cached authentication flag
// is not a grant. Invocation still goes through the runtime resolver.
type AuthoringTool struct {
	Kind, Provider, ProviderLabel, ProviderDescription string
	Plugin, Identifier, Name, Label, Description       string
	Tags                                               []string
	Parameters                                         []Object
	Input                                              json.RawMessage
	Output                                             Object
	Responses                                          ResponseContracts
	NeedsCredentials, CachedAuth                       bool
}

// ResponseContracts describes the body returned by the remote action.
// It does not add selectors to the Tool node's native message channels.
type ResponseContracts struct {
	State   string           `json:"state"`
	Schemas []ResponseSchema `json:"schemas"`
}

type ResponseSchema struct {
	Status    string `json:"status"`
	MediaType string `json:"media_type"`
	Schema    Object `json:"schema"`
}

func ActionResponses(operation Object) ResponseContracts {
	result := ResponseContracts{State: "absent", Schemas: []ResponseSchema{}}
	responses, _ := operation["responses"].(Object)
	if len(responses) > 64 {
		result.State = "oversized"
		return result
	}
	var schema any
	var code string
	for status, raw := range responses {
		if !strings.EqualFold(status, "2xx") && !(len(status) == 3 && status[0] == '2' && status[1] >= '0' && status[1] <= '9' && status[2] >= '0' && status[2] <= '9') {
			continue
		}
		response, _ := raw.(Object)
		content, _ := response["content"].(Object)
		media, _ := content["application/json"].(Object)
		v, ok := media["schema"]
		if !ok {
			continue
		}
		if code != "" {
			result.State = "ambiguous"
			return result
		}
		code, schema = status, v
	}
	if code == "" {
		return result
	}
	shape, ok := schema.(Object)
	if !ok {
		result.State = "unsupported"
		return result
	}
	remaining := 512
	if reason := schemaLimit(shape, 0, &remaining); reason != "" {
		result.State = reason
		return result
	}
	encoded, err := pyjson.CompactSorted(shape)
	if err != nil {
		result.State = "unsupported"
		return result
	}
	if len(encoded) > 8192 {
		result.State = "oversized"
		return result
	}
	result.State = "declared"
	result.Schemas = append(result.Schemas, ResponseSchema{code, "application/json", shape})
	return result
}

// Bound traversal before serializing. No external or local $refs are resolved.
func schemaLimit(value any, depth int, remaining *int) string {
	*remaining--
	if depth > 12 || *remaining < 0 {
		return "oversized"
	}
	switch v := value.(type) {
	case Object:
		if _, ok := v["$ref"]; ok {
			return "unsupported"
		}
		if len(v) > 512 {
			return "oversized"
		}
		for k, x := range v {
			if utf8.RuneCountInString(k) > 8192 {
				return "oversized"
			}
			if state := schemaLimit(x, depth+1, remaining); state != "" {
				return state
			}
		}
	case []any:
		if len(v) > 512 {
			return "oversized"
		}
		for _, x := range v {
			if state := schemaLimit(x, depth+1, remaining); state != "" {
				return state
			}
		}
	case string:
		if utf8.RuneCountInString(v) > 8192 {
			return "oversized"
		}
	case nil, bool, float64, json.Number, int:
	default:
		return "unsupported"
	}
	return ""
}
