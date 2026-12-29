package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	envKey     = regexp.MustCompile(`^[\pL_][\pL\pN_]*$`)
	envComment = regexp.MustCompile(`[\s\p{Z}]+#.*$`)
	envDefault = regexp.MustCompile(`\$\{[^}:]*(?::-([^}]*))?\}`)
)

func invalidEnv(message string) error { return identity.Reject(400, "invalid_env_file", message) }

// Build assignments are isolated from the API process environment. A
// substitution can use its explicit default, never a server credential.
func envValue(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if raw[0] != '"' && raw[0] != '\'' {
		return envDefault.ReplaceAllString(envComment.ReplaceAllString(raw, ""), "$1"), true
	}
	quote := raw[0]
	var b strings.Builder
	for i := 1; i < len(raw); i++ {
		ch := raw[i]
		if ch == quote {
			rest := strings.TrimSpace(raw[i+1:])
			return envDefault.ReplaceAllString(b.String(), "$1"), rest == "" || strings.HasPrefix(rest, "#")
		}
		if ch == '\\' && i+1 < len(raw) {
			i++
			next := raw[i]
			if next == '\\' || next == '\'' {
				b.WriteByte(next)
				continue
			}
			if quote == '"' {
				if j := strings.IndexByte("\"abfnrtv", next); j >= 0 {
					b.WriteByte("\"\a\b\f\n\r\t\v"[j])
					continue
				}
			}
			b.WriteByte('\\')
			ch = next
		}
		b.WriteByte(ch)
	}
	return "", false
}

func applyEnv(current []map[string]any, text string) ([]map[string]any, error) {
	var order []string
	entries := map[string]map[string]any{}
	for _, item := range current {
		for _, field := range []string{"key", "name", "env_name", "variable"} {
			key, _ := item[field].(string)
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if _, ok := entries[key]; !ok {
				order = append(order, key)
				entries[key] = item
			}
			break
		}
	}
	for _, raw := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029", r) }) {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, invalidEnv("env line must contain '='")
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, invalidEnv("env key must not be blank")
		}
		if !envKey.MatchString(key) || utf8.RuneCountInString(key) > 255 {
			return nil, invalidEnv("invalid env key '" + key + "'")
		}
		if value == "" {
			if _, ok := entries[key]; ok {
				entries[key] = nil
			}
			continue
		}
		v, ok := envValue(value)
		if !ok {
			return nil, invalidEnv("env value for " + key + " is invalid")
		}
		if _, ok := entries[key]; !ok {
			order = append(order, key)
		}
		entries[key] = map[string]any{"name": key, "key": key, "value": v}
	}
	vars := make([]map[string]any, 0, len(order))
	for _, key := range order {
		if item := entries[key]; item != nil {
			vars = append(vars, item)
		}
	}
	return vars, nil
}
