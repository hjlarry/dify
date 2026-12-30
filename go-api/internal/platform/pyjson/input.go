package pyjson

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var groupedInteger = regexp.MustCompile(`^[+-]?[0-9]+(_[0-9]+)+$`)

// InputInteger accepts integer strings, digit separators and decimal zero suffixes used
// by OpenAPI query and header validation.
func InputInteger(value string) (int, error) {
	s := strings.TrimSpace(value)
	if i, frac, ok := strings.Cut(s, "."); ok && len(frac) > 0 && strings.Trim(frac, "0") == "" {
		s = i
	}
	if strings.Contains(s, "_") && groupedInteger.MatchString(s) {
		s = strings.ReplaceAll(s, "_", "")
	}
	return strconv.Atoi(s)
}

// InputBool accepts Pydantic's boolean spellings in JSON request fields.
func InputBool(raw any) (bool, bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(v) {
		case "1", "on", "t", "true", "y", "yes":
			return true, true
		case "0", "off", "f", "false", "n", "no":
			return false, true
		}
	case json.Number:
		if n, err := v.Float64(); err == nil && (n == 1 || n == 0) {
			return n == 1, true
		}
	}
	return false, false
}
