package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type memoryConfig struct {
	Query  string `json:"query_prompt_template"`
	Window struct {
		Enabled bool
		Size    int
	}
	Prefix *struct{ User, Assistant string } `json:"role_prefix"`
}

type promptConfig struct {
	Template json.RawMessage `json:"prompt_template"`
	Options  struct {
		Jinja []variableSelector `json:"jinja2_variables"`
	} `json:"prompt_config"`
	Memory  *memoryConfig
	Vision  visionConfig
	Context struct {
		Enabled bool
		Path    engine.Selector `json:"variable_selector"`
	}
}
type promptMessage struct {
	Role, Text string
	Edition    string `json:"edition_type"`
	Jinja      string `json:"jinja2_text"`
}

type promptHistory struct {
	messages []provider.Object
	logs     []engine.Fields
}

func (h promptHistory) text(user, assistant string) string {
	var lines []string
	for _, msg := range h.logs {
		prefix := user
		if msg["role"] == "assistant" {
			prefix = assistant
		}
		if s, _ := msg["text"].(string); s != "" {
			lines = append(lines, prefix+": "+s)
		}
	}
	return strings.Join(lines, "\n")
}

func (c *modelCall) history(ctx context.Context, m *memoryConfig, vision visionConfig) (promptHistory, error) {
	if m == nil || c.runtime.History == nil {
		return promptHistory{}, nil
	}
	limit := 500
	if m.Window.Enabled && m.Window.Size > 0 {
		limit = min(limit, m.Window.Size)
	}
	budget, err := provider.HistoryBudget(ctx, c.runtime.Client, c.req, c.declaration)
	if err != nil {
		return promptHistory{}, err
	}
	turns, err := c.runtime.History(ctx, c.req.Model, limit)
	if err != nil {
		return promptHistory{}, err
	}
	if len(turns) > limit {
		turns = turns[len(turns)-limit:]
	}
	// Prepare multimodal content once. Count the exact messages the model will
	// receive and discard their corresponding log entries at the same boundary.
	h := modelCall{runtime: c.runtime, schema: c.schema, bytes: c.bytes}
	if err := h.chatHistory(ctx, turns, vision); err != nil {
		return promptHistory{}, err
	}
	c.bytes = h.bytes
	skip, err := provider.HistoryOffset(ctx, c.runtime.Client, c.req.Model, h.req.Messages, budget)
	if err != nil {
		return promptHistory{}, err
	}
	return promptHistory{h.req.Messages[skip:], h.prompts[skip:]}, nil
}

func (c *modelCall) chatHistory(ctx context.Context, turns []Turn, vision visionConfig) error {
	for _, turn := range turns {
		c.text("user", turn.User, turn.User)
		if vision.Enabled {
			if err := c.addFiles(ctx, "user", turn.Files, vision.Configs.Detail, turn.User != ""); err != nil {
				return err
			}
		}
		c.text("assistant", turn.Assistant, turn.Assistant)
		if vision.Enabled {
			if err := c.addFiles(ctx, "assistant", turn.AssistantFiles, vision.Configs.Detail, turn.Assistant != ""); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *modelCall) contextValue(ctx context.Context, r engine.Reader, p promptConfig) (string, string, []engine.File, error) {
	if !p.Context.Enabled {
		return "", "", nil, nil
	}
	v, found := r.Get(p.Context.Path)
	if !found || v.Kind() == engine.Null {
		return "", "", nil, nil
	}
	if v.Kind() == engine.String || v.Kind() == engine.Secret {
		return v.Text(), v.Log(), nil, nil
	}
	items, ok := v.Raw().([]any)
	if !ok {
		return "", "", nil, nil
	}
	var lines []string
	var files []engine.File
	for _, item := range items {
		if str, ok := item.(string); ok {
			lines = append(lines, str)
			continue
		}
		obj, _ := item.(engine.Fields)
		content, ok := obj["content"]
		if !ok {
			return "", "", nil, &engine.NodeError{Type: "InvalidContextStructureError", Message: "Invalid context structure"}
		}
		if summary, _ := obj["summary"].(string); summary != "" {
			lines = append(lines, summary)
		}
		lines = append(lines, fmt.Sprint(content))
		meta, _ := obj["metadata"].(engine.Fields)
		id, _ := meta["segment_id"].(string)
		if meta["_source"] != "knowledge" {
			continue
		}
		c.sources = append(c.sources, RetrievalSource(obj))
		if id != "" && c.runtime.Attachments != nil {
			part, err := c.runtime.Attachments(ctx, id)
			if err != nil {
				return "", "", nil, err
			}
			files = append(files, part...)
		}
	}
	value := strings.TrimSpace(strings.Join(lines, "\n"))
	return value, value, files, nil
}

func jinjaText(v engine.Value) string {
	switch x := v.Raw().(type) {
	case []any:
		var lines []string
		for _, item := range x {
			if child, err := engine.NewValue(item); err == nil {
				lines = append(lines, jinjaText(child))
			}
		}
		return strings.TrimSpace(strings.Join(lines, "\n"))
	case engine.Fields:
		meta, _ := x["metadata"].(engine.Fields)
		if content, ok := x["content"]; ok && meta["_source"] != nil {
			return fmt.Sprint(content)
		}
	}
	return v.Text()
}

func (c *modelCall) jinjaInputs(r engine.Reader, selectors []variableSelector) (engine.Fields, bool, error) {
	args := engine.Fields{}
	masked := false
	for _, sel := range selectors {
		val, found := r.Get(sel.Path)
		if !found {
			return nil, false, missingPromptVariable(sel.Path)
		}
		args[sel.Name] = jinjaText(val)
		c.inputs[sel.Name] = args[sel.Name]
		if val.Sensitive() {
			c.inputs[sel.Name] = val.Log()
			masked = true
		}
	}
	return args, masked, nil
}

func missingPromptVariable(path engine.Selector) error {
	return &engine.NodeError{Type: "VariableNotFoundError", Message: "Variable not found: " + strings.Join(path, ".")}
}

type promptText struct {
	text, log string
	files     []engine.File
}

// Interpolate only authored selectors. User text, including retrieved content
// containing template delimiters, is data and must not trigger another lookup.
func (c *modelCall) render(r engine.Reader, source, contextValue, logValue string, query bool) (promptText, error) {
	var plain, log strings.Builder
	var files []engine.File
	for _, part := range engine.ParseTemplate(source) {
		if part.Selector == nil {
			plain.WriteString(strings.ReplaceAll(part.Text, "{{#context#}}", contextValue))
			log.WriteString(strings.ReplaceAll(part.Text, "{{#context#}}", logValue))
			continue
		}
		v, found := r.Get(part.Selector)
		if !found {
			return promptText{}, missingPromptVariable(part.Selector)
		}
		plain.WriteString(v.Text())
		if v.Sensitive() {
			log.WriteString(v.Log())
		} else {
			log.WriteString(v.Text())
		}
		key := "#" + strings.Join(part.Selector, ".") + "#"
		switch {
		case v.Sensitive():
			c.inputs[key] = v.Log()
		case v.Kind() == engine.Null:
			if !query {
				c.inputs[key] = ""
			}
		default:
			c.inputs[key] = v.Raw()
		}
		if v.Kind() == engine.FileKind || v.Kind() == engine.ArrayFile {
			collectFiles(v.Raw(), &files)
		}
	}
	return promptText{plain.String(), log.String(), files}, nil
}

func (c *modelCall) prompt(ctx context.Context, r engine.Reader, p promptConfig) error {
	var msgs []promptMessage
	chat := len(p.Template) > 0 && p.Template[0] == '['
	if chat {
		if err := json.Unmarshal(p.Template, &msgs); err != nil {
			return errors.New("invalid chat template")
		}
	} else {
		var msg promptMessage
		if err := json.Unmarshal(p.Template, &msg); err != nil {
			return errors.New("invalid completion template")
		}
		msg.Role = "user"
		msgs = []promptMessage{msg}
	}
	value, logged, attachments, err := c.contextValue(ctx, r, p)
	if err != nil {
		return err
	}
	if value != "" {
		c.inputs["#context#"] = logged
	}
	if len(attachments) > 0 {
		c.inputs["#context_files#"] = attachments
	}
	args, masked, err := c.jinjaInputs(r, p.Options.Jinja)
	if err != nil {
		return err
	}
	history, err := c.history(ctx, p.Memory, p.Vision)
	if err != nil {
		return err
	}
	var query promptText
	if p.Memory != nil {
		if p.Memory.Query != "" {
			query, err = c.render(r, p.Memory.Query, "", "", true)
			if err != nil {
				return err
			}
		} else if v, ok := r.Get(engine.Selector{"sys", "query"}); ok {
			query = promptText{text: v.Text(), log: v.Log()}
		}
	}
	for _, m := range msgs {
		if m.Role != "user" && m.Role != "system" && m.Role != "assistant" {
			return errors.New("invalid prompt role")
		}
		var content promptText
		if m.Edition == "jinja2" {
			if c.runtime.Renderer == nil {
				return errtext.New("Jinja renderer unavailable")
			}
			content.text, err = c.runtime.Renderer.Render(ctx, m.Jinja, args)
			content.log = content.text
			if masked {
				content.log = "********************"
			}
		} else {
			content, err = c.render(r, m.Text, value, logged, false)
		}
		if err != nil {
			return err
		}
		if !chat {
			content, err = completionText(p.Memory, history, query, content)
			if err != nil {
				return err
			}
		}
		c.text(m.Role, content.text, content.log)
		if chat {
			if err := c.addFiles(ctx, m.Role, content.files, p.Vision.Configs.Detail, false); err != nil {
				return err
			}
		}
	}
	if chat {
		c.req.Messages = append(c.req.Messages, history.messages...)
		c.prompts = append(c.prompts, history.logs...)
		c.text("user", query.text, query.log)
		if err := c.addFiles(ctx, "user", query.files, p.Vision.Configs.Detail, false); err != nil {
			return err
		}
	}
	files, err := p.Vision.files(r)
	if err != nil {
		return err
	}
	if len(files) > 0 {
		c.inputs["#files#"] = files
		if err := c.addFiles(ctx, "user", files, p.Vision.Configs.Detail, true); err != nil {
			return err
		}
	}
	if p.Vision.Enabled {
		if c.runtime.AttachmentFiles != nil {
			previous := c.runtime.Files
			c.runtime.Files = c.runtime.AttachmentFiles
			defer func() { c.runtime.Files = previous }()
		}
		return c.addFiles(ctx, "user", attachments, p.Vision.Configs.Detail, true)
	}
	return nil
}

func completionText(m *memoryConfig, h promptHistory, q, body promptText) (promptText, error) {
	var history string
	if len(h.messages) > 0 {
		if m == nil || m.Prefix == nil {
			return promptText{}, &engine.NodeError{Type: "MemoryRolePrefixRequiredError", Message: "Memory role prefix is required for completion model."}
		}
		history = h.text(m.Prefix.User, m.Prefix.Assistant)
	}
	convert := func(s, query string) string {
		if strings.Contains(s, "#histories#") {
			s = strings.ReplaceAll(s, "#histories#", history)
		} else {
			s = history + "\n" + s
		}
		if query != "" {
			s = query + "\n" + s
		}
		return s
	}
	return promptText{text: convert(body.text, q.text), log: convert(body.log, q.log)}, nil
}
