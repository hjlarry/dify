package usecase

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type upgradeAccessStore struct {
	creationStore
	members    []domain.SpaceMember
	visibility string
	channels   domain.SpaceChannels
	tags       []string
}

func (s *upgradeAccessStore) SpaceMembers(_ context.Context, a domain.SpaceSubject, members []domain.SpaceMember) ([]domain.SpaceMember, error) {
	s.members = members
	return members, domain.ValidateMembers(a.Account, members)
}
func (s *upgradeAccessStore) SetSpaceVisibility(_ context.Context, _ domain.SpaceSubject, v string) error {
	s.visibility = v
	return nil
}
func (s *upgradeAccessStore) SpacePolicy(_ context.Context, _ domain.SpaceSubject, c *domain.SpaceExternalChange) (domain.SpaceExternalAccess, error) {
	s.channels = c.SpaceChannels
	return domain.SpaceExternalAccess{}, nil
}
func (s *upgradeAccessStore) SpaceTags(_ context.Context, _ domain.SpaceSubject, ids []string) ([]domain.SpaceTag, error) {
	s.tags = ids
	return nil, nil
}

func TestUpgradeAccess(t *testing.T) {
	s, target, _ := productService(t)
	store := &upgradeAccessStore{}
	s.Store = store
	member, tag := uuid.NewString(), uuid.NewString()
	expected := domain.Object{"name": "City", "type": "string"}
	j := domain.UpgradeStep{Tenant: target.Tenant, Owner: target.User, Control: target.Control,
		Config:      domain.Object{"enable_api": true, "metadata_fields": []any{expected, expected}},
		Permissions: domain.Object{"visibility": "partial_members", "member_account_ids": []any{target.User, member}},
		Bindings:    []domain.Object{{"caller_kind": "workflow"}}, Tags: []string{tag}}
	create, pages := 0, 0
	available, cycle := false, false
	field := domain.Object{"id": uuid.NewString(), "name": "City", "type": "string", "count": 0, "rowVersion": 1, "createdAt": "2026-06-01T00:00:00Z", "updatedAt": "2026-06-01T00:00:00Z"}
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		if g.User != target.User || g.Tenant != target.Tenant || g.Control != target.Control {
			t.Fatal("wrong user")
		}
		switch g.Operation {
		case "listMetadataFields":
			pages++
			if c.Query["limit"] != "100" {
				t.Fatal(c)
			}
			if c.Query["cursor"] == "" || cycle {
				return domain.Object{"data": []any{}, "nextCursor": "next"}, nil
			}
			if c.Query["cursor"] != "next" {
				t.Fatal(c)
			}
			data := []any{}
			if available {
				data = append(data, field)
			}
			return domain.Object{"data": data, "nextCursor": nil}, nil
		case "createMetadataField":
			if !reflect.DeepEqual(c.Payload, expected) {
				t.Fatal(c)
			}
			create++
			available = true
			return field, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	for range 2 {
		if v := s.migrateUpgradeAccess(t.Context(), j); v.Next != "finalizing" {
			t.Fatal(v)
		}
	}
	if create != 1 || pages != 4 || !reflect.DeepEqual(store.members, []domain.SpaceMember{{Account: member, Role: "viewer"}}) || store.visibility != "partial_members" ||
		store.channels != (domain.SpaceChannels{Service: true, Workflow: true}) || !reflect.DeepEqual(store.tags, []string{tag}) {
		t.Fatal(store, create, pages)
	}
	store.members = nil
	expected["type"] = "number"
	if v := s.migrateUpgradeAccess(t.Context(), j); v.Reason != "Metadata field 'City' has an incompatible type" || store.members != nil {
		t.Fatal(v)
	}
	cycle = true
	if v := s.migrateUpgradeAccess(t.Context(), j); v.Failure == "" || pages != 8 || create != 1 {
		t.Fatal(v, pages)
	}
}
