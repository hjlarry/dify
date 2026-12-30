package generation

import (
	"encoding/json"
	"fmt"
	"strings"

	"golang.org/x/text/cases"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

const SuggestionSystem = "You help a user start building a Dify app by proposing example build instructions. " +
	"Each suggestion must be a SHORT (at most 8 words), concrete, and BUILDABLE instruction " +
	"describing an app to generate for the given app type. Make the suggestions diverse — cover " +
	"different use cases. When the listed knowledge bases or installed tools fit a suggestion, " +
	"prefer them, but NEVER invent tools or knowledge bases that are not listed. " +
	"Reply with ONLY a JSON array of strings and nothing else."

func ToolID(t provider.AuthoringTool) string {
	prefix := ""
	if t.Kind == "mcp" {
		prefix = "mcp:"
	}
	return prefix + t.Provider + "/" + t.Name
}

func quoted(s string) string {
	v, _ := pyjson.CompactSorted(s)
	return v
}

func FormatTools(tools []provider.AuthoringTool) string {
	lines := make([]string, 0, len(tools))
	for _, t := range tools {
		line := "- " + ToolID(t)
		if t.Label != "" && t.Label != t.Name {
			line += " (" + t.Label + ")"
		}
		line += " [provider_id=" + quoted(t.Provider) + "; tool_name=" + quoted(t.Name)
		if t.Kind == "api" || t.Kind == "mcp" {
			line += "; provider_type=" + quoted(t.Kind)
		}
		line += "]"
		desc := []rune(strings.TrimSpace(strings.ReplaceAll(t.Description, "\n", " ")))
		if len(desc) > 120 {
			desc = append(desc[:117], '.', '.', '.')
		}
		if len(desc) > 0 {
			line += " — " + string(desc)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func SuggestionPrompt(mode, language string, count int, datasets []string, tools []provider.AuthoringTool) string {
	label := "Workflow — single-shot automation"
	if mode == "advanced-chat" {
		label = "Chatflow — conversational multi-turn"
	}
	var sections []string
	if len(datasets) > 0 {
		sections = append(sections, "Knowledge bases:\n- "+strings.Join(datasets, "\n- "))
	}
	if len(tools) > 0 {
		lines := strings.Split(FormatTools(tools[:min(len(tools), 20)]), "\n")
		sections = append(sections, "Installed tools:\n"+strings.Join(lines[:min(len(lines), 20)], "\n"))
	}
	lines := []string{"App type: " + label}
	if len(sections) > 0 {
		lines = append(lines, strings.Join(sections, "\n\n")+"\n\n")
	}
	lines = append(lines, fmt.Sprintf("Return exactly %d distinct ideas as a JSON array of strings.", count))
	if language != "" {
		lines = append(lines, "Write every idea in this language: "+language+".")
	}
	return strings.Join(lines, "\n")
}

func Suggestions(input string, count int) []string {
	out := []string{}
	i, j := strings.IndexByte(input, '['), strings.LastIndexByte(input, ']')
	if i < 0 || j <= i {
		return out
	}
	text, ok := modelJSON(input[i:j+1], false)
	var list []any
	if !ok || json.Unmarshal([]byte(text), &list) != nil {
		return out
	}
	seen := map[string]bool{}
	fold := cases.Fold()
	for _, v := range list {
		s, _ := v.(string)
		idea := strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "\"'"))
		key := fold.String(idea)
		if idea == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, idea)
		if len(out) == count {
			break
		}
	}
	return out
}
