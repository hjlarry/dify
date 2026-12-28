package nodes

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Prompt data adapted from the Apache-2.0 Graphon 0.10.0 distribution
// (nodes/question_classifier/template_prompts.py and
// nodes/parameter_extractor/prompts.py). See prompts/LICENSE. Placeholders
// are normalized and the static example messages are preformatted.
//
//go:embed prompts/graphon.json
var graphonPrompts []byte

// Dify 1.21.1, api/core/llm_generator/prompts.py.
//
//go:embed prompts/structured.txt
var structuredPrompt string

type example struct{ User, Assistant, Args string }
type specialPrompt struct {
	System, User, Completion string
	Examples                 []example
}

var prompts = func() struct{ Classifier, Extractor, Function specialPrompt } {
	var v struct{ Classifier, Extractor, Function specialPrompt }
	if err := json.Unmarshal(graphonPrompts, &v); err != nil {
		panic(err)
	}
	return v
}()

type specialConfig struct {
	Model       modelConfig
	Instruction string
	Memory      *memoryConfig
	Vision      visionConfig
}

func (c *modelCall) special(ctx context.Context, in engine.Invocation, cfg specialConfig, p specialPrompt, query engine.Value, structure string, masked bool) error {
	turns, err := c.history(ctx, cfg.Memory)
	if err != nil {
		return err
	}
	var history []string
	for _, turn := range turns {
		if turn.User != "" {
			history = append(history, "Human: "+turn.User)
		}
		if turn.Assistant != "" {
			history = append(history, "Assistant: "+turn.Assistant)
		}
	}
	inst := in.Variables.Render(cfg.Instruction)
	render := strings.NewReplacer(
		"{{histories}}", strings.Join(history, "\n"),
		"{{instruction}}", inst.Text(), "{{classification_instructions}}", inst.Text(),
		"{{categories}}", structure, "{{structure}}", structure,
		"{{input_text}}", query.Text(), "{{text}}", query.Text(), "{{content}}", query.Text())
	add := func(role, template string) {
		text := render.Replace(template)
		log := text
		if masked || inst.Sensitive() || query.Sensitive() {
			log = "********************"
		}
		c.text(role, text, log)
	}
	if c.mode == "completion" {
		if p.Completion == "" {
			return &engine.NodeError{Type: "InvalidModelModeError", Message: "Model mode completion not support."}
		}
		add("user", "\n"+p.Completion)
	} else {
		add("system", p.System)
		for _, e := range p.Examples {
			c.text("user", e.User, e.User)
			c.message("assistant", e.Assistant, e.Assistant)
			if e.Args != "" {
				id := strings.ReplaceAll(uuid.NewString(), "-", "")
				call := engine.Fields{"id": id, "type": "function", "function": engine.Fields{"name": extractFunction, "arguments": e.Args}}
				c.req.Messages[len(c.req.Messages)-1]["tool_calls"] = []any{call}
				c.text("tool", "Great! You have called the function with the correct parameters.", "")
				c.req.Messages[len(c.req.Messages)-1]["tool_call_id"] = id
				c.text("assistant", "I have extracted the parameters, let's move on.", "")
			}
		}
		add("user", p.User)
	}
	files, err := cfg.Vision.files(in.Variables)
	if err != nil {
		return err
	}
	if in.Node.Type == "parameter-extractor" {
		if files == nil {
			files = []engine.File{}
		}
		c.inputs["files"] = files
	}
	return c.addFiles(ctx, "user", files, cfg.Vision.Configs.Detail, true)
}
