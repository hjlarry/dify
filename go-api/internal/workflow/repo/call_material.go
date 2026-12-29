package repo

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type CallMaterial struct {
	engine.File
	Key string `json:"-"`
}

// CallMaterials checks an already authenticated parent. Preserve first
// occurrence order regardless of the database's result order.
func (s Runs) CallMaterials(ctx context.Context, p domain.CallParent, refs []string, partial bool) ([]CallMaterial, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if !p.Valid() || len(refs) > 100 {
		return nil, domain.ErrMaterialScope
	}
	arg := sqlc.AgentCallMaterialsParams{Tenant: p.Tenant, Launch: p.ID, Root: p.Root, Native: p.Native}
	var ids []string
	seen := map[string]bool{}
	for _, ref := range refs {
		id, err := domain.MaterialID(ref)
		if err != nil {
			return nil, err
		}
		if seen[id] {
			continue
		}
		ids = append(ids, id)
		seen[id] = true
		if slices.Contains(p.Config.Uploads, id) {
			arg.Uploads = append(arg.Uploads, id)
		} else {
			arg.Tools = append(arg.Tools, id)
		}
	}
	rows, err := sqlc.New(s.Pool).AgentCallMaterials(ctx, arg)
	if err != nil {
		return nil, domain.ErrMaterialCheck
	}
	byID := map[string]CallMaterial{}
	for _, row := range rows {
		ext := row.Extension
		if row.Method == "tool_file" {
			ext = strings.TrimPrefix(path.Ext(row.Name), ".")
		}
		byID[row.ID] = CallMaterial{Key: row.ObjectKey, File: engine.File{Type: domain.MaterialKind(row.Media), TransferMethod: row.Method, Reference: engine.FileReference(row.ID), Filename: row.Name, Size: row.Size, MIMEType: row.Media, Extension: ext}}
	}
	if !partial && len(ids) != len(rows) {
		for _, id := range arg.Tools {
			if _, ok := byID[id]; !ok {
				return nil, domain.ErrMaterialScope
			}
		}
		return nil, domain.ErrMaterialMissing
	}
	out := make([]CallMaterial, 0, len(rows))
	for _, id := range ids {
		if f, ok := byID[id]; ok {
			out = append(out, f)
		}
	}
	return out, nil
}
