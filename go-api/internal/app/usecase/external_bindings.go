package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
)

// Resolve enterprise permissions before opening the draft transaction.
func (s *Service) CheckExternalDraft(ctx context.Context, sc domain.Scope, raw []byte) error {
	if !bytes.Contains(raw, []byte("external_a2a")) && !bytes.ContainsRune(raw, '\\') {
		return nil
	}
	var doc domain.WorkflowDocument
	if err := json.Unmarshal(raw, &doc.Graph); err != nil {
		return domain.ErrExternalInput
	}
	nodes := doc.ExternalNodes()
	if len(nodes) == 0 {
		return nil
	}
	access, err := s.ExternalAccess(ctx, sc, false, false)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		b, err := n.ExternalBinding()
		if err != nil {
			return err
		}
		if b.Agent != "" && !access.Visible.All && !slices.Contains(access.Visible.IDs, b.Agent) {
			return domain.ErrForbidden
		}
	}
	return nil
}

// Export/import and copy restore only an accessible exact identity in the
// same workspace. Unresolved references remain editable with a blank target.
func (s *Service) PrepareExternalImport(ctx context.Context, sc domain.Scope, doc *domain.WorkflowDocument) error {
	nodes := doc.ExternalNodes()
	if len(nodes) == 0 {
		return nil
	}
	access, err := s.ExternalAccess(ctx, sc, false, false)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		binding, _ := node.Data["agent_binding"].(map[string]any)
		raw, err := json.Marshal(binding["original_reference"])
		if err != nil {
			return err
		}
		ref, err := domain.DecodeExternalReference(raw)
		if err != nil {
			return err
		}
		if err = node.MakeExternalPortable(ref); err != nil {
			return err
		}
		if ref != nil && ref.Workspace == sc.Tenant && uuid.Validate(ref.Agent) == nil && (access.Visible.All || slices.Contains(access.Visible.IDs, ref.Agent)) {
			node.Data["agent_binding"].(map[string]any)["agent_id"] = ref.Agent
		}
	}
	return nil
}
