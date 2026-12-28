package domain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Agent transfers are backend capabilities. Only the separately issued
// message file card may carry a URL to an end user.
const transferURL = `(?:https?://[^\s/?#"'<>()]+)?/files/agent-call/(?:download|upload)\?[^\s"'<>)]*`

var (
	transferLink  = regexp.MustCompile(`(?i)!?\[([^\[\]\n]*)\]\(\s*<?` + transferURL + `>?\s*\)`)
	transferPlain = regexp.MustCompile("(?i)" + transferURL)
	linkStart     = regexp.MustCompile(`(?i)!?\[|/|https?:|h(?:t(?:t(?:p(?:s)?)?)?)?$|!$`)
)

func WithoutTransfers(text string) string {
	return transferPlain.ReplaceAllString(transferLink.ReplaceAllString(text, "$1"), "")
}

type FileReply struct{ tail strings.Builder }

func (f *FileReply) Push(delta string) string {
	if f.tail.Len() > 0 {
		f.tail.WriteString(delta)
		return ""
	}
	if match := linkStart.FindStringIndex(delta); match != nil {
		f.tail.WriteString(delta[match[0]:])
		return delta[:match[0]]
	}
	return delta
}

func (f *FileReply) Finish() string {
	text := WithoutTransfers(f.tail.String())
	f.tail.Reset()
	return text
}

func AgentText(value any) (string, error) {
	if value == nil {
		return "", nil
	}
	if s, ok := value.(string); ok {
		return s, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "", err
	}
	return pyjson.Format(buf.Bytes(), false), nil
}

func AgentAnswer(output any) (string, error) {
	if fields, ok := output.(map[string]any); ok {
		if s, ok := fields["text"].(string); ok {
			return s, nil
		}
	}
	return AgentText(output)
}

// Only whole segments are folded on the wire. A coincidental word boundary
// must not swallow a real repetition in the final answer.
func RemainingAnswer(streamed, final string) string {
	if strings.HasPrefix(final, streamed) {
		return final[len(streamed):]
	}
	if strings.HasSuffix(streamed, final) {
		return ""
	}
	return final
}

// TrimAgentHistory separates the last persisted process row from the
// authoritative answer. Find the longest suffix-prefix match in linear time.
func TrimAgentHistory(text, answer string) string {
	n := min(len(text), len(answer))
	if n == 0 {
		return text
	}
	if strings.HasSuffix(text, answer[:n]) {
		return text[:len(text)-n]
	}
	matched := 0
	lengths := make([]int, n)
	for i := 1; i < n; i++ {
		for matched > 0 && answer[matched] != answer[i] {
			matched = lengths[matched-1]
		}
		if answer[matched] == answer[i] {
			matched++
		}
		lengths[i] = matched
	}
	matched = 0
	for i := len(text) - n; i < len(text); i++ {
		for matched > 0 && answer[matched] != text[i] {
			matched = lengths[matched-1]
		}
		if answer[matched] == text[i] {
			matched++
		}
	}
	return text[:len(text)-matched]
}
