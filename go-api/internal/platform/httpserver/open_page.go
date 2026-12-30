package httpserver

import (
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type InvalidInput struct {
	Type    string `json:"type"`
	Loc     []any  `json:"loc"`
	Message string `json:"msg"`
}

func ValidationFailed(w http.ResponseWriter, details ...InvalidInput) {
	WriteJSON(w, 422, map[string]any{"code": "invalid_param", "message": "Request validation failed", "status": 422, "details": details})
}

// OpenPage is the shared /openapi/v1 list envelope. Strict query models
// reject extra fields. Duplicate keys retain their first value.
type OpenPage struct{ Page, Limit int }

var groupedInteger = regexp.MustCompile(`^[+-]?[0-9]+(_[0-9]+)+$`)

// OpenInteger accepts integer strings, digit separators and decimal zero suffixes used
// by OpenAPI query and header validation.
func OpenInteger(value string) (int, error) {
	s := strings.TrimSpace(value)
	if i, frac, ok := strings.Cut(s, "."); ok && len(frac) > 0 && strings.Trim(frac, "0") == "" {
		s = i
	}
	if strings.Contains(s, "_") && groupedInteger.MatchString(s) {
		s = strings.ReplaceAll(s, "_", "")
	}
	return strconv.Atoi(s)
}

func ParseOpenPage(w http.ResponseWriter, r *http.Request, defaultLimit int, strict bool, extra ...string) (OpenPage, bool) {
	p := OpenPage{1, defaultLimit}
	q := r.URL.Query()
	var details []InvalidInput
	number := func(k string, value *int) {
		if !q.Has(k) {
			return
		}
		n, err := OpenInteger(q.Get(k))
		switch {
		case err != nil:
			details = append(details, InvalidInput{"int_parsing", []any{k}, "Input should be a valid integer, unable to parse string as an integer"})
		case n < 1:
			details = append(details, InvalidInput{"greater_than_equal", []any{k}, "Input should be greater than or equal to 1"})
		case k == "limit" && n > 100:
			details = append(details, InvalidInput{"less_than_equal", []any{k}, "Input should be less than or equal to 100"})
		default:
			*value = n
		}
	}
	number("page", &p.Page)
	number("limit", &p.Limit)
	for _, k := range slices.Sorted(maps.Keys(q)) {
		if strict && k != "page" && k != "limit" && !slices.Contains(extra, k) {
			details = append(details, InvalidInput{"extra_forbidden", []any{k}, "Extra inputs are not permitted"})
		}
	}
	if len(details) > 0 {
		ValidationFailed(w, details...)
		return p, false
	}
	return p, true
}

func (p OpenPage) Bounds(total int) (int, int) {
	if p.Page-1 > total/p.Limit {
		return total, total
	}
	start := (p.Page - 1) * p.Limit
	return start, start + min(total-start, p.Limit)
}

func (p OpenPage) Write(w http.ResponseWriter, op string, params map[string]any, total int, items any) {
	_, end := p.Bounds(total)
	hints := []map[string]any{}
	if end < total {
		next := map[string]any{}
		maps.Copy(next, params)
		next["page"], next["limit"] = p.Page+1, p.Limit
		hints = append(hints, map[string]any{"op": op, "input": next, "summary": "Next page", "form": nil})
	}
	WriteJSON(w, 200, map[string]any{"hints": hints, "page": p.Page, "limit": p.Limit, "total": total, "has_more": end < total, "data": items})
}
