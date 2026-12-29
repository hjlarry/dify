package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNewSkillDraft(t *testing.T) {
	draft, err := NewDraft(Create{Tags: []string{" Demo ", "DEMO", "Straße", "STRASSE", strings.Repeat("名", 42)}})
	if err != nil || draft.Manual || draft.Display != Untitled || !strings.HasPrefix(draft.Name, Placeholder+"-") || *draft.Files[0].Content != EmptyDraft || !slices.Equal(draft.Tags, []string{"Demo", "Straße", strings.Repeat("名", 32)}) {
		t.Fatal(draft, err)
	}
	if _, err = Tags([]string{"a", "b", "c", "d", "e", "f"}); err == nil {
		t.Fatal("tag limit")
	}
	for _, name := range []string{"Bad", "hi_world", "--", "hi--world", "test-", strings.Repeat("a", 65), "a/b", "../x", "x\nv"} {
		if _, err = Name(name); err == nil {
			t.Error(name)
		}
	}
	if got := generatedName(" Hello World! ", map[string]bool{"hello-world": true}); got != "hello-world-2" {
		t.Fatal(got)
	}
	for _, p := range []string{"../escape", "x/../../z", "/etc/x", "a\\..\\..\\b", "foo\x00bar", "./", "a\nb"} {
		if _, err := Path(p); err == nil {
			t.Fatal(p)
		}
	}
	if p, err := Path(" ./a/../docs\\file.txt "); err != nil || p != "docs/file.txt" {
		t.Fatal(p, err)
	}
}

// Headers captured with yaml.safe_dump using the 1.21.1 emitter options.
func TestSkillFrontmatter(t *testing.T) {
	for _, v := range []struct{ name, description, display, want string }{
		{"clean-room", "检查报价", "报价校验", "name: clean-room\ndescription: 检查报价\nmetadata:\n  display-name: 报价校验\n"},
		{"101", "", "Quick: check", "name: '101'\ndescription: ''\nmetadata:\n  display-name: 'Quick: check'\n"},
		{"no", "Never", "on", "name: 'no'\ndescription: Never\nmetadata:\n  display-name: 'on'\n"},
	} {
		s := Skill{Name: v.name, Display: v.display, Description: v.description}
		text, err := s.Markdown("\n# test")
		if err != nil || text != "---\n"+v.want+"---\n# test" {
			t.Errorf("%q %v", text, err)
		}
		if v.description != "" {
			var parsed Skill
			if err = parsed.ResolveMetadata(text); err != nil || parsed.Name != v.name || parsed.Description != v.description || parsed.Display != v.display {
				t.Fatal(parsed, err)
			}
		}
	}
	s := Skill{Display: "改名"}
	content, err := s.WithDisplayName("---\nname: hello\nmetadata:\n  custom: ok\nx: 42\n---\nbody")
	if err != nil || !strings.Contains(content, "custom: ok") || !strings.Contains(content, "x: 42") || !strings.Contains(content, "display-name: 改名") || !strings.HasSuffix(content, "---\nbody") {
		t.Fatal(content, err)
	}
	for _, v := range []struct {
		text, code string
		line       int
	}{
		{EmptyDraft, "missing_skill_name", 2},
		{"---\r\ndescription: test\r\nname: a--b\r\n---\r\n", "invalid_skill_name", 3},
		{"---\nname: hello\ndescription: ''\n---", "missing_skill_description", 3},
		{"---\nname: on\ndescription: ok\n---", "missing_skill_name", 2},
		{"---\nname: a\ndescription: " + strings.Repeat("界", 1025) + "\n---", "invalid_skill_description", 3},
	} {
		var failure *Failure
		if err := s.ResolveMetadata(v.text); !errors.As(err, &failure) || failure.Code != v.code || failure.Details["line"] != v.line {
			t.Errorf("%s %v", v.code, err)
		}
	}
}

func TestPublishedSkillMarkdown(t *testing.T) {
	b := Binding{Name: "my-skill", Description: "旧版本", Display: "My Skill"}
	same := "---\nname: my-skill\ndescription: 旧版本\n---\nbody\n"
	for _, text := range []string{same, "plain text", "---\n[bad\n---\n"} {
		if b.PreviewMarkdown(text) != text {
			t.Fatal(text)
		}
	}
	b.Name, b.Display, b.Description = "renamed", "新名称", "操作说明"
	changed := b.PreviewMarkdown("---\nname: old\ndescription: old\nmetadata:\n  license: MIT\nextra: preserved\n---\n\n\nbody\n")
	for _, part := range []string{"name: renamed", "description: 操作说明", "display-name: 新名称", "license: MIT", "extra: preserved", "---\n\nbody\n"} {
		if !strings.Contains(changed, part) {
			t.Fatal(changed)
		}
	}
}
