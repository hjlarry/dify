package transport

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

func TestOpenMCPResult(t *testing.T) {
	catalog := mcpCatalog{"get.workspace": {}}
	for _, tc := range []struct {
		status     int
		version    string
		structured bool
	}{
		{200, mcp.Default, false}, {200, mcp.Latest, true}, {422, mcp.Latest, false}, {429, mcp.Latest, false},
	} {
		out := &operationResponse{status: tc.status, header: http.Header{}}
		out.header.Set("Content-Type", "application/problem+json; charset=utf-8")
		out.header.Set("Retry-After", "005")
		out.body.WriteString(`{"id":9007199254740993,"hints":[null,{"op":"other"},{"op":"get.workspace"}]}`)
		got := catalog.result(out, tc.version, 40000)
		if got.Content[0]["text"] != `{"hints":[{"op":"get.workspace"}],"id":9007199254740993}` || got.IsError != (tc.status >= 400) || (got.Structured != nil) != tc.structured {
			t.Error(tc, got)
		}
		if (len(got.Content) == 2) != (tc.status == 429) || tc.status == 429 && got.Content[1]["text"] != "Retry after 5 seconds." {
			t.Error(tc, got)
		}
	}
	got := toolJSON(map[string]any{"x": strings.Repeat("💡", 1000)}, mcp.Latest, 7, false)
	if got.Structured != nil || got.Content[0]["text"] != `{"x":"💡` || !strings.Contains(got.Content[1]["text"], "at 7 of 1,008 characters") {
		t.Fatal(got)
	}
	if got := toolJSON(map[string]any{}, mcp.Latest, 99, false); !strings.Contains(mcpText(got), `"structuredContent":{}`) {
		t.Error(got)
	}
	if got := catalog.result(&operationResponse{status: 500}, mcp.Default, 0); !got.IsError || !strings.Contains(got.Content[0]["text"], "500") {
		t.Error(got)
	}
}

func TestOpenMCPGuide(t *testing.T) {
	for _, file := range append(mcpGuide.Skill.Files, guideFile{}) {
		got := skillGuide(file.Path)
		var v struct {
			Skill string
			Files []guideFile
		}
		if got.IsError || len(got.Content) != 1 || json.Unmarshal([]byte(got.Content[0]["text"]), &v) != nil || v.Skill != "difyctl" {
			t.Fatal(file.Path)
		}
		if file.Path == "" {
			if len(v.Files) != 14 || v.Files[0].Path != "SKILL.md" {
				t.Error("missing guide files")
			}
		} else if len(v.Files) != 1 || v.Files[0] != file {
			t.Error(file.Path)
		}
	}
	if !skillGuide("../missing").IsError {
		t.Error("unknown guide path")
	}
}
