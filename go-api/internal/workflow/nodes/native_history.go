package nodes

import (
	"bytes"
	"cmp"
	"encoding/json"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"slices"
	"strings"
)

func textBytes(s string) int {
	var b strings.Builder
	pyjson.Quote(&b, s)
	return b.Len() - 2
}

// Python stores execution metadata with json.dumps defaults. Account for
// separators outside strings, ASCII escapes, and UTF-16 surrogate pairs.
func actionBytes(value any) int {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return 1 << 30
	}
	total := 0
	quoted, escaped := false, false
	for _, r := range b.String() {
		switch {
		case r == '\n':
			continue
		case r >= 0x10000:
			total += 12
		case r >= 0x7f:
			total += 6
		default:
			total++
		}
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
		}
		if !quoted && (r == ',' || r == ':') {
			total++
		}
	}
	return total
}

type detail struct {
	object       engine.Fields
	key, text    string
	size, marker int
}

func fitActionText(text string, budget int) string {
	runes := []rune(text)
	low, high := 0, len(runes)
	for low < high {
		mid := (low + high + 1) / 2
		if textBytes(string(runes[:mid])) <= budget {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return string(runes[:low])
}

func fillActionFields(fields []detail, remaining int) int {
	slices.SortStableFunc(fields, func(a, b detail) int { return cmp.Compare(a.size, b.size) })
	for i, d := range fields {
		share := remaining / (len(fields) - i)
		if d.size > share {
			if d.key != "error" {
				continue
			}
			d.text = fitActionText(d.text, share)
			d.size = textBytes(d.text)
		}
		d.object[d.key] = d.text
		remaining -= d.size
		if d.marker > 0 {
			delete(d.object, d.key+"_truncated")
			remaining += d.marker
		}
	}
	return remaining
}

// Reserve call summaries first, then errors, then complete input/output
// strings. Rebalance earlier attempts without rewriting any live event.
func boundActions(logs []engine.Fields, limit int) ([]engine.Fields, bool) {
	if actionBytes(logs) <= limit {
		return logs, false
	}
	remaining := limit - 2
	var errors, details []detail
	for i, entry := range logs {
		data := entry["data"].(engine.Fields)
		var pending []detail
		for _, key := range []string{"tool_input", "tool_output"} {
			text := data[key].(string)
			if text == "" {
				continue
			}
			marker := key + "_truncated"
			cost := 0
			if data[marker] != true {
				cost = len(marker) + 10
			}
			if n := textBytes(text); n > cost {
				pending = append(pending, detail{data, key, text, n, cost})
				data[key], data[marker] = "", true
			}
		}
		msg, _ := entry["error"].(string)
		if msg != "" {
			entry["error"] = ""
		}
		cost := actionBytes(entry)
		if i > 0 {
			cost += 2
		}
		if cost > remaining {
			logs = logs[:i]
			break
		}
		remaining -= cost
		if msg != "" {
			errors = append(errors, detail{entry, "error", msg, textBytes(msg), 0})
		}
		details = append(details, pending...)
	}
	fillActionFields(details, fillActionFields(errors, remaining))
	return logs, true
}
