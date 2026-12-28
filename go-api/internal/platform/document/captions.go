package document

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	voice  = regexp.MustCompile(`^<v(?:\.[^ >]+)* ([^>]+)>`)
	cueTag = regexp.MustCompile(`<[^>]*>`)
)

func captions(text string) string {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	var parts []string
	var speaker string
	var content []string
	flush := func() {
		if len(content) > 0 {
			parts = append(parts, fmt.Sprintf(`%s "%s"`, speaker, strings.Join(content, " ")))
		}
	}
	for _, block := range strings.Split(text, "\n\n") {
		_, timing, ok := strings.Cut(block, "-->")
		if !ok {
			continue
		}
		_, line, ok := strings.Cut(timing, "\n")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		name := ""
		if m := voice.FindStringSubmatch(line); len(m) > 1 {
			name = m[1]
		}
		if name != speaker || name == "" {
			flush()
			content = nil
			speaker = name
		}
		content = append(content, cueTag.ReplaceAllString(line, ""))
	}
	flush()
	return strings.Join(parts, "\n")
}
