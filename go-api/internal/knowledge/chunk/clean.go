// Package chunk prepares the same cleaned parent and child text for index
// previews and for the ingestion worker.
package chunk

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var (
	controls      = regexp.MustCompile(`[\x00-\x08\x0B\x0C\x0E-\x1F\x7F\x{fffe}]`)
	newlines      = regexp.MustCompile(`\n{3,}`)
	horizontal    = regexp.MustCompile(`[\t\f\r \x{a0}\x{1680}\x{180e}\x{2000}-\x{200a}\x{202f}\x{205f}\x{3000}]{2,}`)
	markdown      = regexp.MustCompile(`\[[^\]]*\]\(https?://[^)]+\)`)
	markdownImage = regexp.MustCompile(`!\[.*?\]\((https?://[^)]+)\)`)
	email         = regexp.MustCompile(`[a-zA-Z0-9_.+-]+@[a-zA-Z0-9-]+\.[a-zA-Z0-9-.]+`)
	url           = regexp.MustCompile(`https?://[^\s\pZ\x{85}]+`)
	placeholder   = regexp.MustCompile(`__MARKDOWN_PLACEHOLDER_([0-9]+)__`)
	leading       = regexp.MustCompile(`^[\x{2000}-\x{2025}\x{2027}-\x{206f}\x{2e00}-\x{2e7f}\x{3000}-\x{300f}\x{3012}-\x{303f}"#$%&'()*+,./:;<=>?@^_\x60~]+`)
)

func stripAddresses(text string) string {
	var saved []string
	save := func(s string) string {
		index := len(saved)
		saved = append(saved, s)
		return "__MARKDOWN_PLACEHOLDER_" + strconv.Itoa(index) + "__"
	}
	text = markdown.ReplaceAllStringFunc(text, save)
	text = markdownImage.ReplaceAllStringFunc(text, func(s string) string {
		parts := markdownImage.FindStringSubmatch(s)
		return save("![image](" + parts[1] + ")")
	})
	text = email.ReplaceAllString(text, "")
	text = url.ReplaceAllString(text, "")
	return placeholder.ReplaceAllStringFunc(text, func(match string) string {
		id, err := strconv.Atoi(match[len("__MARKDOWN_PLACEHOLDER_") : len(match)-2])
		if err == nil && id < len(saved) {
			return saved[id]
		}
		return match
	})
}

func clean(text string, rules []domain.CleanRule) string {
	text = strings.ReplaceAll(text, "<|", "<")
	text = strings.ReplaceAll(text, "|>", ">")
	text = controls.ReplaceAllString(text, "")
	for _, r := range rules {
		if r.Enabled == nil || !*r.Enabled {
			continue
		}
		switch r.ID {
		case "remove_extra_spaces":
			text = horizontal.ReplaceAllString(newlines.ReplaceAllString(text, "\n\n"), " ")
		case "remove_urls_emails":
			text = stripAddresses(text)
		}
	}
	return text
}
