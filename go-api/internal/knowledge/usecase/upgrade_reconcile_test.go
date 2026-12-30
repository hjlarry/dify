package usecase

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type reconcileStore struct {
	creationStore
	events []domain.UpgradeProgress
}

func (r *reconcileStore) RecordUpgradeDocument(_ context.Context, _ *domain.UpgradeReconciliation, event domain.UpgradeProgress) error {
	r.events = append(r.events, event)
	return nil
}

func TestUpgradeReconciliation(t *testing.T) {
	s, p, remote := productService(t)
	store := &reconcileStore{}
	s.Store = store
	logical := uuid.NewString()
	source := uuid.NewString()
	j := &domain.UpgradeReconciliation{Owner: p.User, Tenant: p.Tenant, Control: p.Control, Config: domain.Object{"metadata_fields": []any{domain.Object{"name": "time", "type": "time"}}},
		Documents: []domain.UpgradeTarget{{ID: "a", Source: source, ProviderItem: "page", Metadata: domain.Object{"time": "invalid"}}, {ID: "b", Source: source, ProviderItem: "absent"}}}
	current := domain.Object{"id": logical, "knowledgeSpaceId": remote, "active": nil, "sourceId": source, "providerItemId": "page", "createdAt": initialAt, "updatedAt": initialAt, "status": "pending", "rowVersion": 1, "userMetadata": domain.Object{}, "title": "test", "enabled": true}
	disables := 0
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		switch g.Operation {
		case "listLogicalDocuments":
			return domain.Object{"data": []any{current}}, nil
		case "updateLogicalDocumentAvailability":
			if g.Resource != logical || c.Payload.(domain.Object)["enabled"] != false {
				t.Fatal(c)
			}
			current["enabled"], current["rowVersion"] = false, 2
			disables++
			return current, nil
		case "updateDocumentMetadata":
			meta := c.Payload.(domain.Object)
			if g.Resource != logical || meta["patch"].(domain.Object)["time"] != "1970-01-01T00:00:00Z" || spaceMetadataRevision(meta["expectedRowVersion"]) != 3 {
				t.Fatal(meta)
			}
			return current, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	if err := s.reconcileUpgrade(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	events := store.events
	if len(events) != 4 || events[0].Logical != logical || events[0].Available || !events[1].Available || events[2].Failure == "" || events[3].Item != "b" || events[3].Failure == "" || events[3].Available {
		t.Fatal(events)
	}
	current["enabled"], current["rowVersion"] = true, 3
	j.Documents = j.Documents[:1]
	j.Documents[0].Applied = true
	j.Documents[0].Logical = logical
	j.Documents[0].Metadata["time"] = 0
	store.events = nil
	if err := s.reconcileUpgrade(t.Context(), j); err != nil || len(store.events) != 1 || store.events[0].Failure != "The new document is still being published" || store.events[0].Finished {
		t.Fatal("metadata write would conflict with publication", err, store.events)
	}
	current["status"] = "ready"
	store.events = nil
	if err := s.reconcileUpgrade(t.Context(), j); err != nil || disables != 1 || len(store.events) != 1 || !store.events[0].Finished {
		t.Fatal(err, disables, store.events)
	}
}

func TestUpgradeDeletionEvidence(t *testing.T) {
	s, p, remote := productService(t)
	store := &reconcileStore{}
	s.Store = store
	logical, id := uuid.NewString(), uuid.NewString()
	j := &domain.UpgradeReconciliation{Owner: p.User, Tenant: p.Tenant, Control: p.Control, Documents: []domain.UpgradeTarget{{ID: "item", Logical: logical}}}
	receipt := domain.Object{"id": id, "knowledgeSpaceId": remote, "checkpoint": "completed", "runState": "completed", "targetType": "logical_document", "targetId": logical, "createdAt": initialAt, "updatedAt": initialAt}
	task := domain.Object{"id": id, "knowledgeSpaceId": remote, "operation": "document_delete", "state": "completed", "documentId": logical, "taskKind": "document", "createdAt": initialAt, "updatedAt": initialAt, "canCancel": false, "canRetry": false, "progressCompleted": 1, "progressFailed": 0, "progressPercent": 100, "progressTotal": 1}
	listed := false
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		switch g.Operation {
		case "listLogicalDocuments":
			return domain.Object{"data": []any{}}, nil
		case "getLogicalDocument":
			return nil, domain.SpaceRejection(404)
		case "listBackgroundTasks":
			if !listed {
				return domain.Object{"data": []any{}}, nil
			}
			return domain.Object{"data": []any{task}}, nil
		case "getDeletionJob":
			return receipt, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	check := func(completed bool) {
		t.Helper()
		store.events = nil
		if err := s.reconcileUpgrade(t.Context(), j); err != nil || len(store.events) != 1 || store.events[0].Finished != completed || (store.events[0].Failure == "") != completed {
			t.Fatal(err, store.events)
		}
	}
	check(false)
	listed = true
	for name, bad := range (domain.Object{"knowledgeSpaceId": uuid.NewString(), "id": uuid.NewString(), "targetId": uuid.NewString(), "targetType": "document", "runState": "queued", "checkpoint": "requested"}) {
		before := receipt[name]
		receipt[name] = bad
		check(false)
		receipt[name] = before
	}
	check(true)
}
