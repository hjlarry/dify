package domain

import (
	"strings"
	"testing"
)

func TestAgentStreamProjection(t *testing.T) {
	for _, c := range []struct{ live, final, remain, history string }{
		{"", "A", "A", ""},
		{"今天", "今天晴朗", "晴朗", ""},
		{"思考。完成", "完成", "", "思考。"},
		{"依然好", "好天气", "好天气", "依然"},
		{"abaabab", "ababc", "ababc", "aba"},
		{"ok", "okok", "ok", ""},
		{"intermediate", "", "", "intermediate"},
	} {
		if v := RemainingAnswer(c.live, c.final); v != c.remain {
			t.Fatal(v, c)
		}
		if v := TrimAgentHistory(c.live, c.final); v != c.history {
			t.Fatal(v, c)
		}
	}
	for _, c := range []struct {
		out  any
		want string
	}{{nil, ""}, {"text", "text"}, {map[string]any{"text": "文本", "metadata": "private"}, "文本"}, {[]any{"<>&", 42}, `["<>&", 42]`}} {
		text, err := AgentAnswer(c.out)
		if err != nil || text != c.want {
			t.Fatal(text, err)
		}
	}
}

func TestAgentTransferFiltering(t *testing.T) {
	for input, want := range map[string]string{
		"见 ![图](https://host:123/files/agent-call/download?key=private) 完成":                                  "见 图 完成",
		"链接 [标题]( </files/agent-call/upload?secret=private> )":                                               "链接 标题",
		"http://example.com/files/AGENT-CALL/upload?token=private then /files/agent-call/download?v=private": " then ",
		"普通 [a](https://example.com/files/a)":                                                                "普通 [a](https://example.com/files/a)",
	} {
		chars := []rune(input)
		for i := range chars {
			var f FileReply
			first := f.Push(string(chars[:i]))
			last := f.Push(string(chars[i:]))
			if strings.Contains(first+last, "private") || first+last+f.Finish() != want {
				t.Fatalf("%s at %d", input, i)
			}
			if f.Push("ok") != "ok" {
				t.Fatal("retained file state")
			}
		}
	}
}
