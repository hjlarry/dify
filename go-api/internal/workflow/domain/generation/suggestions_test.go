package generation

import (
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestSuggestionCatalogue(t *testing.T) {
	tools := []provider.AuthoringTool{{Kind: "mcp", Provider: "docs", Name: "q", Label: "搜索", Description: "\n 搜索\n文件\n"}, {Kind: "api", Provider: "a", Name: "list", Label: "list", Description: strings.Repeat("宽", 121)}}
	expect := `- mcp:docs/q (搜索) [provider_id="docs"; tool_name="q"; provider_type="mcp"] — 搜索 文件
- a/list [provider_id="a"; tool_name="list"; provider_type="api"] — ` + strings.Repeat("宽", 117) + "..."
	if got := FormatTools(tools); got != expect {
		t.Fatal(got)
	}
	if got := SuggestionPrompt("workflow", "", 3, nil, nil); got != "App type: Workflow — single-shot automation\nReturn exactly 3 distinct ideas as a JSON array of strings." {
		t.Fatal(got)
	}
	text := SuggestionPrompt("advanced-chat", "", 4, nil, slices.Repeat(tools, 14))
	if strings.Count(text, "provider_type=") != 20 {
		t.Fatal("incorrect tool sample length")
	}
	if got := Suggestions(`Try ["'First'"," "," FIRST",1,"two","three"]`, 2); !slices.Equal(got, []string{"First", "two"}) {
		t.Fatal(got)
	}
}
