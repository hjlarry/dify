package nodes

import (
	"context"

	"github.com/santhosh-tekuri/jsonschema/v6"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type llmConfig struct {
	promptConfig
	Model      modelConfig
	Reasoning  string        `json:"reasoning_format"`
	Structured engine.Fields `json:"structured_output"`
	Switch     *bool         `json:"structured_output_switch_on"`
	Legacy     bool          `json:"structured_output_enabled"`
}

func LLM(rt ModelRuntime) engine.Executor {
	return func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		var cfg llmConfig
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		if cfg.Reasoning != "" && cfg.Reasoning != "separated" && cfg.Reasoning != "tagged" {
			return engine.Result{}, llmError("Invalid reasoning format")
		}
		call, err := rt.prepare(ctx, in, cfg.Model)
		if err != nil {
			return engine.Result{}, err
		}
		out := engine.Result{Inputs: call.inputs}
		if err := call.prompt(ctx, in.Variables, cfg.promptConfig); err != nil {
			return out, err
		}
		out.Sources = call.sources
		var schema *jsonschema.Schema
		enabled := cfg.Legacy
		if cfg.Switch != nil {
			enabled = *cfg.Switch
		}
		if enabled && cfg.Structured != nil {
			if len(call.req.Messages) == 0 {
				return out, &engine.NodeError{Type: "NoPromptFoundError", Message: "No prompt found in the LLM configuration."}
			}
			schema, err = call.outputSchema(cfg.Structured)
			if err != nil {
				return out, err
			}
		}
		stream := &modelStream{id: in.Node.ID, separate: cfg.Reasoning == "separated", emit: emit}
		var files []engine.File
		result, err := call.invoke(ctx, &out, func(chunk provider.Chunk) error {
			switch content := chunk.Delta.Message["content"].(type) {
			case string:
				return stream.feed(content)
			case []any:
				for _, item := range content {
					part, ok := item.(engine.Fields)
					if !ok {
						return provider.ErrProtocol
					}
					text, _ := part["data"].(string)
					if part["type"] != "text" {
						file, err := call.saveFile(ctx, part)
						if err != nil {
							return err
						}
						files = append(files, file)
						text = file.Markdown()
						if file.Type == "image" {
							text = "![](" + file.Link() + ")"
						}
					}
					if err := stream.feed(text); err != nil {
						return err
					}
				}
			case nil:
			default:
				return provider.ErrProtocol
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		text, reason, err := stream.finish()
		if err != nil {
			return out, err
		}
		structured := result.Structured
		if schema != nil {
			if structured == nil {
				structured = answerObject(text)
			}
			if structured == nil || schema.Validate(structured) != nil {
				return out, llmError("Structured output validation failed (stage=result, path=$)")
			}
		}
		var finish any
		if result.FinishReason != "" {
			finish = result.FinishReason
		}
		out.Process["finish_reason"] = finish
		out.Outputs = engine.Fields{"text": text, "reasoning_content": reason, "usage": result.Usage, "finish_reason": finish}
		out.Order = []string{"text", "reasoning_content", "usage", "finish_reason"}
		if structured != nil {
			out.Outputs["structured_output"] = structured
			out.Order = append(out.Order, "structured_output")
		}
		if len(files) > 0 {
			attachments, err := engine.Typed(engine.ArrayFile, files)
			if err != nil {
				return out, err
			}
			out.Outputs["files"] = attachments
			out.Order = append(out.Order, "files")
		}
		if emit != nil {
			if err := emit(engine.Chunk{Selector: engine.Selector{in.Node.ID, "text"}, Final: true}); err != nil {
				return out, err
			}
		}
		return out, nil
	}
}
