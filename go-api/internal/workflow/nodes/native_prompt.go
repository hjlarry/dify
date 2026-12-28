package nodes

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type NativeJob struct {
	Outputs []NativeOutput `json:"declared_outputs"`
	Routes  struct {
		Enabled bool
		Routes  []struct{ ID, Name, Label string }
	} `json:"output_routes"`
	Mode   string
	Prompt string `json:"workflow_prompt"`
	Refs   []struct {
		Selector     engine.Selector
		Node         string `json:"node_id"`
		Output, Name string
	} `json:"previous_node_output_refs"`
}

type NativeContext struct {
	Job, User   string
	Images      []engine.File
	Truncations []engine.Fields
}

var nativeMention = regexp.MustCompile(`\[\x{00a7}([^\x{00a7}]+)\x{00a7}\]|\x{00a7}(output:[^\x{00a7}]+)\x{00a7}`)

func expandNativePrompt(prompt string, resolve func(kind, id string) string) string {
	return strings.TrimSpace(nativeMention.ReplaceAllStringFunc(prompt, func(m string) string {
		raw := strings.Trim(m, "[]\u00a7")
		parts := strings.SplitN(raw, ":", 3)
		if len(parts) < 2 {
			return m
		}
		kind, id, label := parts[0], parts[1], ""
		if len(parts) == 3 {
			label = parts[2]
			if label == "output" {
				kind, id, label = "output", kind, id
			}
		}
		if resolve != nil {
			if value := resolve(kind, id); value != "" {
				return value
			}
		}
		if label != "" {
			return label
		}
		return id
	}))
}

func (j NativeJob) selectors() [][]string {
	if j.Prompt != "" {
		return domain.AgentSelectors(j.Prompt)
	}
	var refs [][]string
	for _, r := range j.Refs {
		selector := r.Selector
		if len(selector) == 0 && r.Node != "" && r.Output != "" {
			selector = []string{r.Node, r.Output}
		}
		refs = append(refs, selector)
	}
	return refs
}

func (j NativeJob) Context(r engine.Reader) (NativeContext, error) {
	var c NativeContext
	c.Job = expandNativePrompt(j.Prompt, func(kind, id string) string {
		if kind == "node_output" {
			for _, ref := range j.Refs {
				if id == ref.Node+"."+ref.Output || len(ref.Selector) >= 2 && id == strings.Join(ref.Selector[:2], ".") {
					return ref.Name
				}
			}
		}
		return ""
	})
	if c.Job == "" {
		c.Job = "Use the workflow user prompt for this run."
	}
	var lines []string
	if query, ok := r.Get(engine.Selector{"sys", "query"}); ok && query.Text() != "" {
		lines = append(lines, "- User query: "+query.Text())
	}
	seen := map[[2]string]bool{}
	if files, ok := r.Get(engine.Selector{"sys", "files"}); ok && files.Kind() != engine.Null {
		if raw, ok := files.Raw().([]any); !ok || len(raw) > 0 {
			lines = append(lines, "- Uploaded workflow files:", "  - sys.files: "+c.summary(files, seen))
		}
	}
	paths := j.selectors()
	if len(paths) > 0 {
		lines = append(lines, "- Previous node outputs:")
	}
	for _, sel := range paths {
		if len(sel) < 2 {
			return c, &engine.NodeError{Type: "invalid_previous_node_output_ref", Message: "Workflow Agent node has invalid previous node output ref."}
		}
		v, ok := r.Get(sel)
		if !ok || v.Sensitive() {
			return c, &engine.NodeError{Type: "missing_previous_node_output", Message: "Workflow Agent node cannot resolve previous node output " + strings.Join(sel, ".") + "."}
		}
		var text string
		if value, ok := v.Raw().(string); ok {
			text = value
			const limit = 4000
			if n := utf8.RuneCountInString(value); n > limit {
				c.Truncations = append(c.Truncations, engine.Fields{"selector": sel, "original_characters": n, "limit": limit, "sent_characters": limit})
				text = string([]rune(value)[:limit]) + "...[truncated]"
			}
		} else {
			text = c.summary(v, seen)
		}
		lines = append(lines, "  - "+strings.Join(sel, ".")+": "+text)
	}
	c.User = "Use the current workflow context."
	if len(lines) > 0 {
		c.User = "Workflow context loaded for this run:\n" + strings.Join(lines, "\n") + "\nThe above workflow context is run-specific. Do not treat it as Agent Soul or persistent memory."
	}
	return c, nil
}

func (c *NativeContext) summary(v engine.Value, seen map[[2]string]bool) string {
	if payload, changed := c.references(v.Raw(), seen); changed {
		if data, err := json.Marshal(payload); err == nil {
			return string(data)
		}
	}
	text := v.Diagnostic()
	if utf8.RuneCountInString(text) > 2000 {
		return string([]rune(text)[:2000]) + "...[truncated]"
	}
	return text
}

// Only typed, authorized File values may become media. Never turn an
// arbitrary model-generated JSON mapping into an authenticated file read.
func (c *NativeContext) references(raw any, seen map[[2]string]bool) (any, bool) {
	changed := false
	switch value := raw.(type) {
	case engine.File:
		ref := value.Reference
		item := engine.Fields{"transfer_method": value.TransferMethod}
		if value.TransferMethod == "remote_url" {
			ref = value.RemoteURL
			item["url"] = ref
		} else {
			item["reference"] = ref
		}
		key := [2]string{value.TransferMethod, ref}
		if value.Type == "image" && !seen[key] {
			seen[key] = true
			c.Images = append(c.Images, value)
		}
		return item, true
	case []any:
		for i, e := range value {
			if v, yes := c.references(e, seen); yes {
				value[i] = v
				changed = true
			}
		}
	case engine.Fields:
		for k, e := range value {
			if v, yes := c.references(e, seen); yes {
				value[k] = v
				changed = true
			}
		}
	}
	return raw, changed
}

func (c NativeContext) userLayer(ctx context.Context, rt ModelRuntime, vision bool) (domain.AgentLayer, error) {
	if !vision || len(c.Images) == 0 {
		return nativePrompt("workflow_user_prompt", "user", c.User), nil
	}
	parts, err := nativeImages(ctx, rt, c.Images, "high")
	if err != nil {
		return domain.AgentLayer{}, err
	}
	return domain.AgentLayer{Name: "user_prompt", Config: engine.Fields{"text": c.User, "files": parts}}, nil
}

func nativeImages(ctx context.Context, rt ModelRuntime, images []engine.File, detail string) ([]any, error) {
	call := modelCall{runtime: rt, schema: modelSchema{Features: []string{"vision"}}}
	parts, err := call.fileParts(ctx, images, detail)
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		f := part.(engine.Fields)
		f["delivery"] = "multimodal"
		f["url"] = nil
		if f["filename"] == "" {
			f["filename"] = "image." + f["format"].(string)
		}
		if f["mime_type"] == "" {
			f["mime_type"] = "image/" + f["format"].(string)
		}
	}
	return parts, nil
}

func nativePrompt(name, field, value string) domain.AgentLayer {
	fields := engine.Fields{"prefix": []any{}, "user": []any{}, "suffix": []any{}}
	fields[field] = value
	return domain.AgentLayer{Name: name, Config: fields}
}
