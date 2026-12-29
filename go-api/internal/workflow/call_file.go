package workflow

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (s *Service) CheckCallObject(ctx context.Context, key string) error {
	if s.Knowledge == nil || s.Knowledge.Files.Objects == nil {
		return domain.ErrCallFileDenied
	}
	// Read only enough to check existence under the active storage driver.
	_, err := s.Knowledge.Files.Objects.Read(ctx, key, 0)
	switch {
	case err == nil, errors.Is(err, blob.ErrSize):
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return domain.CallError("file_deleted")
	default:
		return domain.ErrCallFileDenied
	}
}

func (s *Service) PublishCallFile(ctx context.Context, p domain.CallParent, child domain.ChildIdentity, ref string, slot *domain.FileSlot) (domain.CallFile, error) {
	var empty domain.CallFile
	if !strings.HasPrefix(ref, "dify-file-ref:") {
		return empty, domain.ErrMaterialReference
	}
	if _, err := s.callPolicy().Parent(ctx, p); err != nil {
		return empty, domain.ErrCallFileDenied
	}
	id, err := domain.MaterialID(ref)
	if err != nil {
		return empty, err
	}
	key, err := s.Runs.CallProducerKey(ctx, p.Tenant, child.Run, id)
	if err != nil {
		return empty, err
	}
	if err = s.CheckCallObject(ctx, key); err != nil {
		return empty, err
	}
	return s.Runs.PublishCallFile(ctx, p, child, id, key, slot)
}

// SupplementFiles is called only for references from an authenticated
// mailbox read. A missing member cannot discard the accompanying answer.
func (s *Service) SupplementFiles(ctx context.Context, p domain.CallParent, refs []string) ([]engine.Fields, bool) {
	available := []engine.Fields{}
	if _, err := s.callPolicy().Parent(ctx, p); err != nil {
		return available, true
	}
	ids := map[string]bool{}
	for _, ref := range refs {
		id, err := domain.MaterialID(ref)
		if err != nil {
			return available, true
		}
		ids[id] = true
	}
	items, err := s.Runs.CallMaterials(ctx, p, refs, true)
	if err != nil {
		return available, true
	}
	for _, item := range items {
		if s.CheckCallObject(ctx, item.Key) == nil {
			available = append(available, engine.Fields{"transfer_method": item.TransferMethod, "reference": item.Reference})
		}
	}
	return available, len(available) != len(ids)
}
