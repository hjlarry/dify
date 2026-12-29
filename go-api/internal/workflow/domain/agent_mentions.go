package domain

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

var agentReference = regexp.MustCompile(`\[\x{a7}agent:[^\x{a7}]*\x{a7}\]`)

func AgentMentionTokens(text string) []string {
	refs := agentReference.FindAllString(text, -1)
	return slices.DeleteFunc(refs, func(ref string) bool {
		label, ok := strings.CutSuffix(strings.TrimPrefix(ref, "[\u00a7agent:"), ":output\u00a7]")
		return ok && !strings.Contains(label, ":") && utf8.RuneCountInString(label) <= 255 && uuid.Validate(label) != nil
	})
}
