package usecase

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// RetrievalFilters validates the workflow's saved filters and resolved conditions
// with the same request model used by direct KnowledgeFS queries.
func RetrievalFilters(raw domain.Object) (domain.Object, error) {
	if len(raw) == 0 {
		return domain.Object{}, nil
	}
	return productPayload("RetrievalMetadataFilters", raw)
}

// datetime.fromisoformat accepts calendar and ISO week dates, with either
// compact or separated time components. Preserve the spelling in requests.
const filterClock = `(?:[01][0-9]|2[0-3])(?:(?:[0-5][0-9]){1,2}|(?::[0-5][0-9]){1,2})?(?:[.,][0-9]+)?`

var filterDate = regexp.MustCompile(`^([0-9]{4})(-[0-9]{2}-[0-9]{2}|[0-9]{4}|-W[0-9]{2}(?:-[1-7])?|W[0-9]{2}[1-7]?)` +
	`(?:(?s:.)` + filterClock + `(?:Z|[+-]` + filterClock + `)?)?$`)

func queryDate(s string) bool {
	m := filterDate.FindStringSubmatch(s)
	if len(m) == 0 || m[1] == "0000" {
		return false
	}
	tail := strings.ReplaceAll(m[2], "-", "")
	if tail[0] == 'W' {
		year, _ := strconv.Atoi(m[1])
		week, _ := strconv.Atoi(tail[1:3])
		_, last := time.Date(year, 12, 28, 0, 0, 0, 0, time.UTC).ISOWeek()
		return week > 0 && week <= last
	}
	_, err := time.Parse("20060102", m[1]+tail)
	return err == nil
}

func validQueryCondition(row domain.Object) bool {
	switch row["name"] {
	case "displayName", "provenance", "retrievalCount", "sourceName", "system":
		return false
	}
	v := row["value"]
	text, isText := v.(string)
	if isText && utf8.RuneCountInString(text) > 512 {
		return false
	}
	op := productText(row, "comparison_operator")
	if op == "empty" || op == "not empty" {
		return true
	}
	switch row["field_type"] {
	case "string":
		switch op {
		case "contains", "not contains", "start with", "end with", "is", "is not", "in", "not in":
			return isText
		}
	case "number":
		switch op {
		case "=", "≠", ">", "<", "≥", "≤":
			return v != nil && !isText
		}
	case "time":
		if op != "is" && op != "before" && op != "after" {
			return false
		}
		if isText {
			return queryDate(text)
		}
		var epoch float64
		switch n := v.(type) {
		case json.Number:
			var err error
			if epoch, err = n.Float64(); err != nil {
				return false
			}
		case float64:
			epoch = n
		case int:
			epoch = float64(n)
		case int64:
			epoch = float64(n)
		default:
			return false
		}
		return !math.IsNaN(epoch) && epoch >= -62135596800 && epoch < 253402300800
	}
	return false
}

func normalizeQueryFilters(row domain.Object) bool {
	for _, key := range []string{"created_after", "created_before"} {
		if row[key] == nil {
			continue
		}
		raw := productText(row, key)
		value := strings.TrimSpace(raw)
		if utf8.RuneCountInString(raw) > 64 || !queryDate(value) {
			return false
		}
		row[key] = value
	}
	for _, key := range []string{"document_types", "entities", "freshness_statuses", "languages", "source_ids", "tags", "node_kinds"} {
		if row[key] == nil {
			continue
		}
		items, ok := row[key].([]any)
		if !ok || len(items) > 100 {
			return false
		}
		seen := map[string]bool{}
		out := items[:0]
		for _, item := range items {
			text, ok := item.(string)
			if !ok || utf8.RuneCountInString(text) > 512 {
				return false
			}
			if key != "node_kinds" {
				text = strings.TrimSpace(text)
			}
			if text == "" {
				return false
			}
			if !seen[text] {
				out = append(out, text)
				seen[text] = true
			}
		}
		row[key] = out
	}
	return true
}
