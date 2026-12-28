package nodes

import (
	"context"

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
