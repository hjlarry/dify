package domain

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

//go:embed mcp_failures.json
var failureSource []byte

var publicFailures struct {
	Codes, Parameters []string
	Categories        map[string]string `json:"by_category"`
	Messages          map[string]string `json:"by_code"`
	Status            map[int]string    `json:"by_status"`
	Unreadable        map[string]string
}

func init() {
	if err := json.Unmarshal(failureSource, &publicFailures); err != nil {
		panic(err)
	}
}

type KnowledgeToolError struct {
	Status  int
	Message string
}

func (e *KnowledgeToolError) Error() string { return e.Message }

func UnreadableDocument(status string) error {
	return &KnowledgeToolError{Message: cmp.Or(publicFailures.Unreadable[status], publicFailures.Unreadable["pending"])}
}

var (
	publicFieldCode = regexp.MustCompile(`^[a-z_]{1,64}$`)
	publicTrace     = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	publicStage     = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,127}$`)
)

func optionalPattern(f Object, key string, re *regexp.Regexp) bool {
	if f[key] == nil {
		return true
	}
	value, _ := f[key].(string)
	return re.MatchString(value)
}

// Never relay an upstream diagnostic or a parameter value. The code must
// belong to the release's public vocabulary, and all prose comes from Dify.
func safeFailure(f Object) string {
	code, _ := f["code"].(string)
	category, _ := f["category"].(string)
	text, _ := f["message"].(string)
	if !slices.Contains(publicFailures.Codes, code) || publicFailures.Categories[category] == "" || text == "" || utf8.RuneCountInString(text) > 1024 {
		return ""
	}
	for k := range f {
		switch k {
		case "code", "category", "message", "stage", "traceId", "trace_id", "action", "parameters", "retryPolicy", "retry_policy":
		default:
			return ""
		}
	}
	switch f["action"] {
	case nil, "configure_model", "configure_parser", "configure_source", "contact_admin", "reupload", "retry":
	default:
		return ""
	}
	policy := f["retryPolicy"]
	if v, ok := f["retry_policy"]; ok {
		policy = v
	}
	switch policy {
	case "automatic", "manual", "after_configuration", "never":
	default:
		return ""
	}
	if !optionalPattern(f, "stage", publicStage) || !optionalPattern(f, "traceId", publicTrace) || !optionalPattern(f, "trace_id", publicTrace) {
		return ""
	}
	if f["parameters"] != nil {
		params, ok := f["parameters"].(map[string]any)
		if !ok || len(params) > 8 {
			return ""
		}
		for key, v := range params {
			if !slices.Contains(publicFailures.Parameters, key) {
				return ""
			}
			switch value := v.(type) {
			case string:
				if utf8.RuneCountInString(value) > 256 {
					return ""
				}
			case float64, bool, json.Number:
			default:
				return ""
			}
		}
	}
	return " [" + code + "] " + cmp.Or(publicFailures.Messages[code], publicFailures.Categories[category])
}

func rejectedFields(body Object) []string {
	violations, ok := body["violations"].([]any)
	if !ok {
		detail, _ := body["error"].(map[string]any)
		violations, _ = detail["issues"].([]any)
	}
	names := map[string]bool{}
	for _, v := range violations[:min(len(violations), 20)] {
		item, _ := v.(map[string]any)
		code, _ := item["code"].(string)
		path, _ := item["path"].([]any)
		if len(path) == 0 || !publicFieldCode.MatchString(code) {
			continue
		}
		var fields []string
		for _, p := range path[:min(len(path), 8)] {
			switch p.(type) {
			case string, float64, json.Number:
				s := []rune(fmt.Sprint(p))
				fields = append(fields, string(s[:min(len(s), 128)]))
			default:
				fields = nil
			}
			if fields == nil {
				break
			}
		}
		if len(fields) > 0 {
			names[strings.Join(fields, ".")] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

func KnowledgeRejection(status int, body Object) error {
	if status == 404 {
		return &KnowledgeToolError{Status: status, Message: "Not found."}
	}
	text := publicFailures.Status[status]
	if text == "" {
		return ErrRetrieval
	}
	failure, _ := body["failure"].(map[string]any)
	text += safeFailure(failure)
	if fields := rejectedFields(body); len(fields) > 0 {
		text += " Refused: " + strings.Join(fields, ", ") + "."
	}
	return &KnowledgeToolError{Status: status, Message: text}
}
