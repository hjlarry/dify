package domain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var (
	agentBearer     = regexp.MustCompile(`(?i)\bbearer[ \t]+[^\s,;]+`)
	agentURL        = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^\s:/@]+):[^\s/@]+@`)
	agentUser       = regexp.MustCompile(`((?:^|\s)(?:-u|--user)(?:[ \t]*|=)['"]?[^\s:'"]+):[^\s'"]+`)
	agentAssignment = regexp.MustCompile(`([\w-]+)["']?[ \t]*[:=]`)
)

func agentSecret(key string) bool {
	key = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "-", ""), "_", ""))
	switch key {
	case "maxtokens", "totaltokens", "prompttokens", "completiontokens", "inputtokens", "outputtokens", "cachedtokens", "reasoningtokens", "tokencount", "tokensused", "tokenlimit", "tokenizer", "contextwindowtokens":
		return false
	}
	if strings.HasSuffix(key, "authorization") || strings.HasSuffix(key, "cookie") || strings.HasSuffix(key, "cookies") {
		return true
	}
	for _, part := range []string{"token", "password", "passwd", "secret", "credential", "apikey", "accesskey", "privatekey", "base64data", "backendbindingref", "sessionsnapshot", "agentcallauthority", "temporarycall", "capability"} {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}

func agentLine(line string) string {
	line = agentURL.ReplaceAllString(line, "$1:[REDACTED]@")
	line = agentUser.ReplaceAllString(line, "$1:[REDACTED]")
	for _, m := range agentAssignment.FindAllStringSubmatchIndex(line, -1) {
		if agentSecret(line[m[2]:m[3]]) {
			line = line[:m[1]] + "[REDACTED]"
			break
		}
	}
	return agentBearer.ReplaceAllString(line, "Bearer [REDACTED]")
}

// AgentLogValue removes sensitive fields before truncation can obscure their
// names or turn structured data into invalid JSON. Limit nesting and the
// number of nodes visited in a single diagnostic.
func AgentLogValue(v any) any {
	remaining := 8192
	return agentLogValue(v, 0, &remaining)
}

func agentLogValue(v any, depth int, remaining *int) any {
	*remaining--
	if depth >= 24 || *remaining < 0 {
		return "[TRUNCATED]"
	}
	switch x := v.(type) {
	case string:
		if trimmed := strings.TrimSpace(x); len(trimmed) > 1 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed)) {
			var obj any
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			if dec.Decode(&obj) == nil {
				b, _ := json.Marshal(agentLogValue(obj, depth+1, remaining))
				return string(b)
			}
		}
		var buf bytes.Buffer
		for first := true; ; first = false {
			line, rest, more := strings.Cut(x, "\n")
			if !first {
				buf.WriteByte('\n')
			}
			buf.WriteString(agentLine(line))
			if !more {
				break
			}
			x = rest
		}
		return buf.String()
	case []any:
		out := make([]any, 0, min(len(x), *remaining))
		for _, item := range x {
			if *remaining <= 0 {
				out = append(out, "[TRUNCATED]")
				break
			}
			out = append(out, agentLogValue(item, depth+1, remaining))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			if *remaining <= 0 {
				out["truncated"] = true
				break
			}
			if agentSecret(k) {
				out[k] = "[REDACTED]"
				*remaining--
				continue
			}
			out[k] = agentLogValue(item, depth+1, remaining)
		}
		return out
	default:
		return v
	}
}
