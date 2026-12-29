package domain

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAgentRosterCopyNames(t *testing.T) {
	base := strings.Repeat("译", 255)
	names := AgentCopyNames(base, 1798800000)
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] || !utf8.ValidString(name) || utf8.RuneCountInString(name) != 255 {
			t.Fatal(name)
		}
		seen[name] = true
	}
	if len(names) != 100 || !strings.HasSuffix(names[0], " copy") || !strings.HasSuffix(names[98], " copy 99") || !strings.HasSuffix(names[99], " copy 1798800000") {
		t.Fatal(names)
	}
}
