package domain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const ProgressPrefix = "native-progress:"
const logBudget = 16385

var credentialSuffix = regexp.MustCompile(`(\[redacted\])[A-Za-z0-9._~+/%=-]+`)

type CallDelta struct{ ID, Text string }

func eventPosition(id string) (uint64, uint64, bool) {
	a, b, has := strings.Cut(id, "-")
	ms, err := strconv.ParseUint(a, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	if !has {
		return ms, 0, true
	}
	n, err := strconv.ParseUint(b, 10, 64)
	return ms, n, err == nil
}

// A crash can persist progress before advancing the observer cursor. Trim
// the overlap by event identity, never by matching fragments of text.
func CallProgress(deltas []CallDelta, anchor string) (string, bool) {
	if len(deltas) == 0 {
		return "", false
	}
	if anchor != "" {
		start := 0
		for i, v := range deltas {
			if v.ID == anchor {
				start = i + 1
				break
			}
		}
		if start == 0 {
			a, b, known := eventPosition(anchor)
			c, d, ordered := eventPosition(deltas[len(deltas)-1].ID)
			if known && ordered && (c < a || c == a && d < b) {
				return "", false
			}
		}
		deltas = deltas[start:]
	}
	var text strings.Builder
	for _, v := range deltas {
		text.WriteString(v.Text)
	}
	return text.String(), true
}

type ProgressLog struct {
	Text      string `json:"text"`
	Tail      string `json:"_native_log_tail"`
	Remaining int    `json:"_native_log_remaining"`
}

func ReadProgressLog(b []byte) (ProgressLog, bool) {
	var fields struct {
		Text      *string `json:"text"`
		Tail      *string `json:"_native_log_tail"`
		Remaining *int    `json:"_native_log_remaining"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&fields) != nil || fields.Text == nil || fields.Tail == nil || fields.Remaining == nil ||
		utf8.RuneCountInString(*fields.Tail) > 96 || *fields.Remaining < 0 || *fields.Remaining > logBudget {
		return ProgressLog{}, false
	}
	return ProgressLog{*fields.Text, *fields.Tail, *fields.Remaining}, true
}

func NewProgressLog() ProgressLog { return ProgressLog{Remaining: logBudget} }

func (v ProgressLog) Replay(b []byte) ProgressLog {
	if next, ok := ReadProgressLog(b); ok {
		return next
	}
	var old struct {
		Text *string `json:"text"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&old) != nil || old.Text == nil {
		return ProgressLog{}
	}
	return v.Add(*old.Text)
}

// Keep up to 96 already-redacted characters to mask credentials split
// across pages. Never persist raw lookbehind in a public log field.
func (v ProgressLog) Add(text string) ProgressLog {
	if v.Remaining <= 0 {
		return ProgressLog{}
	}
	runes := []rune(text)
	part := callLogText(string(runes[:min(len(runes), v.Remaining-1)]), 0)
	if v.Tail != "" {
		part = redactCallText(v.Tail + part)
	}
	safe := credentialSuffix.ReplaceAllString(part, "$1")
	delta, ok := strings.CutPrefix(safe, v.Tail)
	if !ok {
		delta = callRedacted
	}
	if len(runes) >= v.Remaining {
		delta += "[truncated]"
	}
	tail := []rune(callSpace.ReplaceAllString(safe, " "))
	return ProgressLog{Text: delta, Tail: string(tail[max(len(tail)-96, 0):]), Remaining: max(0, v.Remaining-len(runes))}
}

var callSpace = regexp.MustCompile(`[\s\p{Z}\x0b\x1c-\x1f\x{85}]+`)
