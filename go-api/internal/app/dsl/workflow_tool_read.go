package dsl

import (
	"context"
	"errors"
	"os"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func (a *AppArchive) expandedBytes() int64 {
	n := int64(len(a.DSL))
	for _, m := range a.members {
		n += m.Size
	}
	return n
}

func (l AgentLimits) checkTools(ctx context.Context, app *AppArchive) error {
	remaining := l.Bytes - app.expandedBytes()
	seen := map[string]bool{}
	for i, tool := range app.Tools {
		if seen[tool.ProviderID] {
			return ErrPackage
		}
		seen[tool.ProviderID] = true
		nested, err := l.OpenWorkflowTool(ctx, app, i)
		if err != nil {
			return err
		}
		remaining -= nested.expandedBytes()
		if err = nested.Close(); err != nil {
			return err
		}
		if remaining < 0 {
			return ErrAgentSize
		}
	}
	return nil
}

// OpenWorkflowTool verifies the member again when materializing a selected
// workflow. The caller must close it. Only one nested ZIP must be open at
// once, independent of the number of tools in the parent package.
func (l AgentLimits) OpenWorkflowTool(ctx context.Context, app *AppArchive, index int) (*AppArchive, error) {
	if index < 0 || index >= len(app.Tools) {
		return nil, ErrPackage
	}
	tool := app.Tools[index]
	f, err := os.CreateTemp("", "dify-workflow-tool-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if err = copyMember(f, app.files[tool.Path], tool.Size, l.Bytes, tool.SHA); err != nil {
		return nil, err
	}
	files, header, err := l.openPackage(ctx, f, tool.Size)
	if err != nil {
		return nil, err
	}
	nested, err := l.readApp(ctx, files, header, true)
	if err != nil {
		return nil, err
	}
	nested.source = f
	return nested, nil
}

func (p *AppArchive) Close() error {
	if p.source == nil {
		return nil
	}
	file := p.source
	p.source = nil
	return errors.Join(file.Close(), os.Remove(file.Name()))
}

func confirmedPackageVersion(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case bool:
		return !v
	case int:
		return v == 0
	case float64:
		return v == 0
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	v, ok := value.(string)
	if !ok || utf8.RuneCountInString(v) > 255 {
		return false
	}
	result := domain.NewImport("")
	return result.CheckVersion(v, false) == nil && result.Status != "pending"
}
