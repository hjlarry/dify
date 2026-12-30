package usecase

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) UpdateSpace(ctx context.Context, tenant, account, control string, raw domain.Object) (domain.Object, error) {
	change, err := productResponse("KnowledgeFSSpaceUpdatePayload", raw)
	if err != nil {
		return nil, domain.ErrProductRequest
	}
	if err = s.SpaceGate.Require(ctx, tenant); err != nil {
		return nil, err
	}
	subject, err := s.SpaceSubject(ctx, tenant, account, control)
	if err != nil {
		return nil, err
	}
	remote, err := s.Store.EditableSpace(ctx, subject)
	if err != nil {
		return nil, err
	}
	// Each side owns its own transaction. Apply access restrictions before
	// contacting KnowledgeFS, and save the background only after metadata.
	if v := productText(change, "visibility"); v != "" {
		if err = s.Store.SetSpaceVisibility(ctx, subject, v); err != nil {
			return nil, err
		}
	}
	payload := domain.Object{}
	for key, field := range map[string]string{"name": "name", "icon": "iconRef", "description": "description"} {
		if value := change[key]; value != nil {
			payload[field] = value
		}
	}
	if len(payload) > 0 {
		if remote == "" || s.ProductJSON == nil {
			return nil, domain.ErrProductOperation
		}
		if err = s.updateSpaceMetadata(ctx, subject, remote, payload); err != nil {
			return nil, err
		}
	}
	if v := productText(change, "icon_background"); v != "" {
		if err = s.Store.SetSpaceBackground(ctx, subject, v); err != nil {
			return nil, err
		}
	}
	return s.SpaceDetail(ctx, tenant, account, control)
}

func spaceMetadataRevision(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i
		}
	case int:
		return int64(n)
	case int64:
		return n
	}
	return 0
}

func (s *Service) updateSpaceMetadata(ctx context.Context, a domain.SpaceSubject, remote string, body domain.Object) error {
	target := ConsoleProduct(a.Tenant, a.Account, a.Control)
	for attempt := 0; ; attempt++ {
		grant, err := s.productGrant(ctx, target, "updateSpace", "")
		if err != nil {
			return err
		}
		if grant.Revision <= 0 || grant.Space != remote {
			return domain.ErrProductOperation
		}
		body["expectedRevision"] = grant.Revision
		result, err := s.ProductJSON(ctx, grant, domain.ProductCall{Payload: body})
		if err == nil {
			row, _ := result.(domain.Object)
			if row["id"] != remote {
				return domain.ErrProductOperation
			}
			return s.Store.AdvanceSpaceRevision(ctx, a, remote, spaceMetadataRevision(row["revision"]))
		}
		if attempt != 0 || !errors.Is(err, domain.SpaceRejection(409)) {
			return err
		}
		// A single retry requires an authorized fresh summary for the same
		// registration. Keep the original conflict if the summary is unavailable.
		detail, readErr := s.SpaceDetail(ctx, a.Tenant, a.Account, a.Control)
		if readErr != nil {
			return readErr
		}
		summary, _ := detail["technical_summary"].(domain.Object)
		revision := spaceMetadataRevision(summary["revision"])
		if summary["knowledge_space_id"] != remote || revision < 1 {
			return err
		}
		if err = s.Store.AdvanceSpaceRevision(ctx, a, remote, revision); err != nil {
			return err
		}
	}
}
