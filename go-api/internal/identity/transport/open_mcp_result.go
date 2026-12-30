package transport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

type toolResult struct {
	Content    []map[string]string `json:"content"`
	IsError    bool                `json:"isError"`
	Structured any                 `json:"structuredContent,omitempty"`
}

func (res *toolResult) addText(text string) {
	res.Content = append(res.Content, map[string]string{"type": "text", "text": text})
}

func toolError(text string) toolResult {
	result := toolResult{IsError: true}
	result.addText(text)
	return result
}

func mcpText(value any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func toolJSON(value any, version string, limit int, failed bool) toolResult {
	result := toolResult{IsError: failed}
	text := mcpText(value)
	if limit <= 0 {
		limit = 40000
	}
	if length := utf8.RuneCountInString(text); length > limit {
		end := 0
		for range limit {
			_, size := utf8.DecodeRuneInString(text[end:])
			end += size
		}
		result.addText(strings.Clone(text[:end]))
		note := message.NewPrinter(language.English).Sprintf("The result was cut at %d of %d characters. The operation ran; calling it again with the same input will not return the rest. Narrow the request with `limit`, a filter, or a more specific operation.", limit, length)
		result.addText(note)
		return result
	}
	result.addText(text)
	if !failed && version >= mcp.Latest {
		if object, ok := value.(map[string]any); ok {
			result.Structured = object
		}
	}
	return result
}

func isJSON(contentType string) bool {
	media, _, _ := mime.ParseMediaType(contentType)
	return media == "application/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")
}

func (catalog mcpCatalog) result(out *operationResponse, version string, limit int) toolResult {
	failed := out.status >= 400
	if !isJSON(out.header.Get("Content-Type")) {
		if failed {
			return toolError(fmt.Sprintf("The operation answered %d without a JSON body.", out.status))
		}
		return toolError("The operation returned a non-JSON response, which a tool call cannot carry.")
	}
	var value any
	decoder := json.NewDecoder(&out.body)
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		value = nil
	}
	if body, ok := value.(map[string]any); ok {
		if hints, ok := body["hints"].([]any); ok {
			kept := hints[:0]
			for _, hint := range hints {
				item, _ := hint.(map[string]any)
				name, _ := item["op"].(string)
				if _, visible := catalog[name]; visible {
					kept = append(kept, hint)
				}
			}
			body["hints"] = kept
		}
	}
	result := toolJSON(value, version, limit, failed)
	if out.status == 429 {
		if seconds, err := strconv.ParseUint(out.header.Get("Retry-After"), 10, 64); err == nil {
			result.addText(fmt.Sprintf("Retry after %d seconds.", seconds))
		}
	}
	return result
}

func skillGuide(request any) toolResult {
	files := mcpGuide.Skill.Files
	if request != nil && request != "" {
		paths := make([]string, 0, len(files))
		found := false
		for _, entry := range files {
			if entry.Path == request {
				files = []guideFile{entry}
				found = true
				break
			}
			paths = append(paths, entry.Path)
		}
		if !found {
			return toolError(fmt.Sprintf("No file `%v` in the skill. Its files: %s.", request, strings.Join(paths, ", ")))
		}
	}
	var result toolResult
	result.addText(mcpText(struct {
		Skill string      `json:"skill"`
		Save  string      `json:"save_as"`
		Files []guideFile `json:"files"`
	}{mcpGuide.Skill.Name, "<skills folder>/" + mcpGuide.Skill.Name + "/<path>", files}))
	return result
}
