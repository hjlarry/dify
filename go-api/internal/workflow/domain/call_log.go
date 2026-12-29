package domain

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const callRedacted = "[redacted]"

var (
	callAuth       = regexp.MustCompile(`(?i)\b(Bearer|Basic)[ \t]+[A-Za-z0-9._~+/%=-]+`)
	callAssignment = regexp.MustCompile(`(?i)(\b(?:access[_-]?token|refresh[_-]?token|auth[_-]?token|dispatch[_-]?token|token|x[_-]?api[_-]?key|x[_-]?inner[_-]?api[_-]?key|api[_-]?key|secret[_-]?key|secret[_-]?access[_-]?key|client[_-]?secret|private[_-]?key|secret|password|cookie|authorization|credentials?|capability|signature|ticket)["']?\s*[:=]\s*)(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s&#,;{}<>]+)`)
)

func callLogText(text string, depth int) string {
	runes := []rune(text)
	suffix := ""
	if len(runes) > 16384 {
		text = string(runes[:16384])
		suffix = "[truncated]"
	} else if t := strings.TrimSpace(text); depth <= 12 && (strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[")) {
		var v any
		if json.Unmarshal([]byte(t), &v) == nil {
			data, _ := json.Marshal(callLog(v, depth+1))
			return string(data)
		}
	}
	return redactCallText(text) + suffix
}

func redactCallText(text string) string {
	text = agentURL.ReplaceAllString(text, "$1:"+callRedacted+"@")
	text = callAuth.ReplaceAllString(text, "$1 "+callRedacted)
	return callAssignment.ReplaceAllString(text, "$1"+callRedacted)
}

func CallLogValue(value any) any { return callLog(value, 0) }
func callLog(value any, depth int) any {
	if depth > 12 {
		return "[truncated]"
	}
	switch v := value.(type) {
	case map[string]any:
		out := map[string]any{}
		for i, key := range slices.Sorted(maps.Keys(v)) {
			if i >= 128 {
				break
			}
			name := callLogText(key, depth)
			normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", ""))
			switch normalized {
			case "ticket", "signedurl", "storagekey", "signature", "raw", "bearer", "authheader":
				out[name] = callRedacted
			default:
				if agentSecret(key) {
					out[name] = callRedacted
				} else {
					out[name] = callLog(v[key], depth+1)
				}
			}
		}
		return out
	case []any:
		out := make([]any, min(len(v), 128))
		for i := range out {
			out[i] = callLog(v[i], depth+1)
		}
		return out
	case string:
		return callLogText(v, depth)
	default:
		return v
	}
}

func temporaryTaskName(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
	runes := []rune(s)
	if len(runes) > 16384 && (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") || strings.Contains(string(runes[:64]), "://")) {
		return callRedacted
	}
	safe := []rune(callLogText(s, 0))
	return strings.TrimSpace(string(safe[:min(64, len(safe))]))
}

var titleBreak = regexp.MustCompile("[\\n\\r\\v\\f\\x1c-\\x1e\\x{85}\\x{2028}\\x{2029}]")

// The conversation list may show a redacted task title, never adjacent
// structured fields or the caller's identity.
func CallTaskTitle(input json.RawMessage) string {
	var v any
	if json.Unmarshal(input, &v) != nil {
		return ""
	}
	if o, ok := v.(map[string]any); ok {
		v = o["task"]
	}
	text, _ := v.(string)
	text = strings.TrimSpace(strings.ReplaceAll(text, "\x00", ""))
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		if len([]rune(text)) > 16384 {
			return ""
		}
		if json.Unmarshal([]byte(text), &v) == nil {
			o, _ := v.(map[string]any)
			text, _ = o["task"].(string)
			text = strings.TrimSpace(strings.ReplaceAll(text, "\x00", ""))
		}
	}
	safe := strings.TrimSpace(callLogText(text, 0))
	if loc := titleBreak.FindStringIndex(safe); loc != nil {
		safe = strings.TrimSpace(safe[:loc[0]])
	}
	runes := []rune(safe)
	return string(runes[:min(len(runes), 255)])
}
