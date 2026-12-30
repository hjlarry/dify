package usecase

import (
	"context"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// Both product lists use opaque cursors. An unexpected cycle must fail a
// delivery instead of consuming its entire lease on repeated page requests.
func (s *Service) upgradePages(ctx context.Context, t ProductTarget, operation, reply, limit string, visit func(domain.Object)) error {
	query := map[string]string{"limit": limit}
	seen := map[string]bool{}
	for {
		page, err := s.ReadProduct(ctx, t, operation, "", domain.ProductCall{Query: query}, reply)
		if err != nil {
			return err
		}
		for _, raw := range page["data"].([]any) {
			visit(raw.(domain.Object))
		}
		if page["next_cursor"] == nil {
			return nil
		}
		cursor, _ := page["next_cursor"].(string)
		if cursor == "" || seen[cursor] {
			return domain.ErrRetrieval
		}
		seen[cursor] = true
		query["cursor"] = cursor
	}
}

func (s *Service) upgradeMetadataFields(ctx context.Context, j domain.UpgradeStep) domain.UpgradeOutcome {
	expected, _ := j.Config["metadata_fields"].([]any)
	if len(expected) == 0 {
		return domain.UpgradeOutcome{}
	}
	t := ConsoleProduct(j.Tenant, j.Owner, j.Control)
	existing := map[string]string{}
	err := s.upgradePages(ctx, t, "listMetadataFields", "MetadataFieldListResponse", "100", func(row domain.Object) {
		existing[domain.Text(row["name"])] = domain.Text(row["type"])
	})
	if err != nil {
		return domain.UpgradeFailure("KnowledgeFS metadata fields could not be listed")
	}
	cmd := ProductWrite{Operation: "createMetadataField", Input: "MetadataFieldCreatePayload", Reply: "MetadataFieldResponse"}
	for _, item := range expected {
		field, _ := item.(domain.Object)
		name, kind := domain.Text(field["name"]), domain.Text(field["type"])
		if current, ok := existing[name]; ok {
			if current != kind {
				return domain.UpgradeFailure(fmt.Sprintf("Metadata field '%s' has an incompatible type", name))
			}
			continue
		}
		_, err = s.WriteProduct(ctx, t, cmd, "", domain.Object{"name": name, "type": kind}, domain.ProductCall{})
		if err != nil {
			return domain.UpgradeFailure("KnowledgeFS metadata field could not be created")
		}
		existing[name] = kind
	}
	return domain.UpgradeOutcome{}
}

func (s *Service) migrateUpgradeAccess(ctx context.Context, j domain.UpgradeStep) domain.UpgradeOutcome {
	a, err := s.SpaceSubject(ctx, j.Tenant, j.Owner, j.Control)
	if err != nil {
		return domain.UpgradeFailure("Upgrade Space was not found")
	}
	if result := s.upgradeMetadataFields(ctx, j); result.Failure != "" {
		return result
	}
	ids, _ := j.Permissions["member_account_ids"].([]any)
	members := make([]domain.SpaceMember, 0, len(ids))
	for _, raw := range ids {
		if id := domain.Text(raw); id != j.Owner {
			members = append(members, domain.SpaceMember{Account: id, Role: "viewer"})
		}
	}
	if _, err = s.Store.SpaceMembers(ctx, a, members); err != nil {
		return domain.UpgradeFailure("Upgrade Space members could not be restored")
	}
	if err = s.Store.SetSpaceVisibility(ctx, a, domain.Text(j.Permissions["visibility"])); err != nil {
		return domain.UpgradeFailure("Upgrade Space visibility could not be restored")
	}
	// Bindings inform the channel switches. Existing apps keep their old
	// dataset references until a user explicitly switches them over.
	change := domain.SpaceExternalChange{}
	change.Service = j.Config["enable_api"] == true
	for _, b := range j.Bindings {
		switch b["caller_kind"] {
		case "agent":
			change.Agent = true
		case "workflow":
			change.Workflow = true
		}
	}
	if _, err = s.Store.SpacePolicy(ctx, a, &change); err != nil {
		return domain.UpgradeFailure("Upgrade Space access could not be restored")
	}
	if _, err = s.Store.SpaceTags(ctx, a, append([]string{}, j.Tags...)); err != nil {
		return domain.UpgradeFailure("Upgrade Space tags could not be restored")
	}
	return domain.UpgradeOutcome{Next: "finalizing"}
}
