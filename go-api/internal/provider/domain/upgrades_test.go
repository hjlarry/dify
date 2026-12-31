package domain_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestUpgradeSelection(t *testing.T) {
	p := domain.Installation{Plugin: "org/p", Identifier: "org/p:1.2.3@0123456789abcdef0123456789abcdef", Source: "marketplace", Version: "1.2.3"}
	u := domain.AbsentUpgrade("tenant")
	if u.Includes(p, "tool", "tool") {
		t.Fatal("default policy enabled")
	}
	u.Setting = "latest"
	for _, mode := range []string{"all", "partial", "exclude"} {
		u.Mode = mode
		for _, match := range []bool{true, false} {
			u.Include = []string{"other/foo"}
			if match {
				u.Include = append(u.Include, p.Plugin)
			}
			u.Exclude = u.Include
			want := mode == "all" || (mode == "partial") == match
			if u.Includes(p, "tool", "tool") != want || u.Includes(p, "tool", "extension") || u.Includes(p, "", "") {
				t.Fatal(mode, match)
			}
			for _, source := range []string{"github", "package", "remote", ""} {
				other := p
				other.Source = source
				if u.Includes(other, "tool", "tool") {
					t.Fatal(mode, source)
				}
			}
		}
	}
	for _, tc := range []struct {
		current, latest string
		fix, all        bool
	}{
		{"1.2.3", "1.2.3", false, false}, {"1.2.3", "1.2.2", true, true}, {"1.2.3", "1.2.4", true, true},
		{"1.2.3", "1.2.03", false, true}, {"1.2.3", "1.2.3.1", false, true}, {"1.2.3", "1.2.4.1", true, true},
		{"1.2.3", "1.2.4.1-rc", false, true}, {"1.2.3-rc", "1.2.4", false, true}, {"1.2", "1.2.1", false, true},
		{"1.2.3", "1.3.4", false, true}, {"2.2.3", "1.2.4", false, true}, {"0.01.5", "0.1.6", true, true},
	} {
		for key, want := range map[string]bool{"disabled": false, "latest": tc.all, "fix_only": tc.fix} {
			u.Setting = key
			if u.Changes(tc.current, tc.latest) != want {
				t.Error(key, tc)
			}
		}
	}
}
