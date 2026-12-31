package nodes

import (
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func DocumentExtractor(files FileLoader, parser document.Extractor, limit int64) engine.Executor {
	if limit <= 0 {
		limit = 64 << 20
	}
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg struct {
			Selector engine.Selector `json:"variable_selector"`
		}
		if err := in.Node.Decode(&cfg); err != nil {
			return engine.Result{}, err
		}
		v, found := in.Variables.Get(cfg.Selector)
		if !found {
			return engine.Result{}, errtext.Errorf("File variable not found for selector: ['%s']", strings.Join(cfg.Selector, "', '"))
		}
		raw := v.Raw()
		if !empty(raw) && v.Kind() != engine.FileKind && v.Kind() != engine.ArrayFile {
			return engine.Result{}, errtext.Errorf("Variable ['%s'] is not an ArrayFileSegment", strings.Join(cfg.Selector, "', '"))
		}
		var list []engine.File
		collectFiles(raw, &list)
		documents, ok := raw.([]any)
		if !ok {
			documents = []any{raw}
		}
		out := engine.Result{Inputs: engine.Fields{"variable_selector": cfg.Selector}, Process: engine.Fields{"documents": documents}}
		texts := make([]string, 0, len(list))
		remaining := limit
		for _, file := range list {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			data, err := loadFile(ctx, files, file, remaining)
			if err != nil {
				if ctx.Err() != nil {
					return out, ctx.Err()
				}
				return out, &engine.NodeError{Type: "FileDownloadError", Message: "Failed to download file"}
			}
			value, err := parser.Extract(ctx, file.Extension, file.MIMEType, data)
			if err != nil {
				if ctx.Err() != nil {
					return out, ctx.Err()
				}
				kind := "TextExtractionError"
				var unsupported document.Unsupported
				if errors.As(err, &unsupported) {
					kind = "UnsupportedFileTypeError"
				}
				return out, &engine.NodeError{Type: kind, Message: err.Error()}
			}
			remaining -= int64(max(len(value), len(data)))
			if remaining < 0 {
				return out, document.ErrSize
			}
			texts = append(texts, value)
		}
		if v.Kind() == engine.FileKind {
			out.Outputs = engine.Fields{"text": texts[0]}
		} else {
			array, err := engine.Typed(engine.ArrayString, texts)
			if err != nil {
				return out, err
			}
			out.Outputs = engine.Fields{"text": array}
		}
		return out, nil
	}
}
