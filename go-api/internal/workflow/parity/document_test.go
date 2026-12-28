package parity

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/platform/document"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (s *sandbox) Load(_ context.Context, file engine.File, limit int64) ([]byte, error) {
	if file.RemoteURL != "https://example.test/document.txt" || limit < 17 {
		return nil, errors.New("unexpected file")
	}
	return []byte("document contents"), nil
}
func (s *sandbox) document(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
	result, err := nodes.DocumentExtractor(s, document.Extractor{}, 0)(ctx, in, emit)
	if err != nil {
		return result, err
	}
	// The recorded mock returns its JS-style array instead of a Segment.
	result.Outputs["text"] = result.Outputs["text"].(engine.Value).Raw()
	s.mu.Lock()
	s.calls = append(s.calls, record{"node": in.Node.ID, "outputs": result.Outputs})
	s.mu.Unlock()
	// The Python fixture labels the input independently of the actual URL.
	result.Inputs = engine.Fields{"file": "mock_file.pdf"}
	return result, nil
}
