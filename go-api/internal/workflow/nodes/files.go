package nodes

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type FileLoader interface {
	Load(context.Context, engine.File, int64) ([]byte, error)
}

// FileAccess is bound by the host to the run's tenant and identity. Store
// writes a tool file and returns an authorized reference for downstream nodes.
type FileAccess interface {
	FileLoader
	Store(context.Context, string, string, []byte) (engine.File, error)
}

func loadFile(ctx context.Context, store FileLoader, file engine.File, limit int64) ([]byte, error) {
	if store == nil || file.Size > limit || limit < 0 {
		return nil, &engine.NodeError{Type: "FileFetchError", Message: "cannot fetch file"}
	}
	b, err := store.Load(ctx, file, limit)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || int64(len(b)) > limit {
		return nil, &engine.NodeError{Type: "FileFetchError", Message: "cannot fetch file"}
	}
	return b, nil
}

// PluginParameter encodes authorized file URLs at the plugin boundary.
func PluginParameter(v any) (any, error) {
	switch x := v.(type) {
	case engine.File:
		if x.URL == "" {
			return nil, errors.New("tool input file URL unavailable")
		}
		return engine.Fields{"dify_model_identity": "__dify__file__", "type": x.Type, "url": x.URL, "mime_type": x.MIMEType, "filename": x.Filename, "size": x.Size, "extension": x.Extension}, nil
	case []any:
		values := make([]any, len(x))
		for i, item := range x {
			value, err := PluginParameter(item)
			if err != nil {
				return nil, err
			}
			values[i] = value
		}
		return values, nil
	default:
		return v, nil
	}
}
