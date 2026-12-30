package domain

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

const traceMaxChars = 16000

var (
	traceSecret = regexp.MustCompile(`(?i)^(?:` + traceSecretLabels + `)$`)
	traceAuth   = regexp.MustCompile(`(?i)\b(Bearer|Basic)[ \t]+[A-Za-z0-9._~+/%=-]+`)
	// RE2 has no backreferences. Cover quoted strings and the escaped JSON
	// values commonly embedded in tool descriptions separately.
	traceAssignment = regexp.MustCompile(`(?i)(\b(?:` + traceSecretLabels + `)(?:\\*["'])?\s*[:=]\s*)("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\\+"[^\r\n]*?\\+"|\\+'[^\r\n]*?\\+'|\[redacted\]|[^\s&#,;{}<>"']+)`)
)

const traceSecretLabels = `x[-_]?inner[-_]?api[-_]?key|x[-_]?api[-_]?key|api[-_]?key|secret[-_]?key|authorization|password|access[-_]?token|refresh[-_]?token|credentials?|private[-_]?key|client[-_]?secret|dispatch[-_]?token|set[-_]?cookie|cookie|bearer|token|signature|ticket|secret`

func traceText(value string) string {
	value = traceAuth.ReplaceAllString(value, "$1 [redacted]")
	value = traceAssignment.ReplaceAllStringFunc(value, func(match string) string {
		parts := traceAssignment.FindStringSubmatch(match)
		raw := parts[2]
		i := len(raw) - len(strings.TrimLeft(raw, `\`))
		quote := ""
		if i < len(raw) && (raw[i] == '"' || raw[i] == '\'') {
			quote = raw[:i+1]
		}
		return parts[1] + quote + "[redacted]" + quote
	})
	if utf8.RuneCountInString(value) > traceMaxChars {
		return string([]rune(value)[:traceMaxChars]) + "[truncated]"
	}
	return value
}

func sanitizeTrace(v any, depth int) any {
	if depth > 12 {
		return "[truncated]"
	}
	switch x := v.(type) {
	case map[string]any:
		result := make(map[string]any, len(x))
		for k, val := range x {
			key := traceText(k)
			if traceSecret.MatchString(strings.ReplaceAll(strings.ReplaceAll(k, "-", ""), "_", "")) {
				result[key] = "[redacted]"
			} else {
				result[key] = sanitizeTrace(val, depth+1)
			}
		}
		return result
	case []any:
		items := make([]any, min(len(x), 256))
		for i := range items {
			items[i] = sanitizeTrace(x[i], depth+1)
		}
		return items
	case string:
		if trimmed := strings.TrimSpace(x); (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && utf8.RuneCountInString(x) <= traceMaxChars {
			var decoded any
			if json.Unmarshal([]byte(x), &decoded) == nil {
				return sanitizeTrace(decoded, depth+1)
			}
		}
		return traceText(x)
	default:
		return v
	}
}

func traceContentKey(key string) bool {
	switch key {
	case "gen_ai.input.messages", "gen_ai.output.messages", "gen_ai.system_instructions", "gen_ai.prompt", "gen_ai.completion", "tool_arguments", "tool_response", "gen_ai.tool.call.arguments", "gen_ai.tool.call.result", "input", "output", "inputs", "outputs":
		return true
	}
	return false
}

func traceMetadataKey(key string) bool {
	switch key {
	case "gen_ai.system", "gen_ai.provider.name", "gen_ai.operation.name", "gen_ai.agent.name", "gen_ai.tool.name", "gen_ai.tool.call.id",
		"logfire.span_type", "llm.model_name", "openinference.span.kind", "dify.llm.total_price", "dify.llm.currency", "dify.agent.execution_state", "dify.external.reported_total_tokens", "dify.external.parent_resolved", "dify.external.step_key", "dify.external.invocation_id",
		"gen_ai.response.time_to_first_token", "dify.llm.time_to_first_token_unit", "dify.llm.time_to_first_token_source", "gen_ai.request.model", "gen_ai.response.model", "gen_ai.response.id", "gen_ai.request.max_tokens", "gen_ai.request.temperature", "gen_ai.request.top_p",
		"dify.trace_id", "dify.tenant_id", "dify.app_id", "dify.agent_id", "dify.invoke_from", "dify.conversation.id", "dify.workflow.id", "dify.workflow.run_id",
		"dify.node.id", "dify.node.execution_id", "dify.tracing.run_id", "dify.tracing.invocation_id", "gen_ai.user.id":
		return true
	}
	return false
}

func safeTraceAttributes(raw map[string]any, content bool) map[string]any {
	if content {
		return sanitizeTrace(raw, 0).(map[string]any)
	}
	attrs := make(map[string]any)
	for k, v := range raw {
		switch v.(type) {
		case float64, json.Number, int, int64, bool:
			if !traceMetadataKey(k) && !strings.HasPrefix(k, "gen_ai.usage.") && !strings.HasPrefix(k, "llm.token_count.") {
				continue
			}
		case string:
			if !traceMetadataKey(k) {
				continue
			}
		default:
			continue
		}
		attrs[k] = sanitizeTrace(v, 0)
	}
	return attrs
}
