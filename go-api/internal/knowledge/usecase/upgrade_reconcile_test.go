package usecase

import (
	"context"
	"errors"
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

type reconciliationQueue struct {
	reconcileStore
	job                   *domain.UpgradeReconciliation
	claims, releases      int
	releaseErr, recordErr error
}

func (q *reconciliationQueue) ClaimUpgradeReconciliation(context.Context) (*domain.UpgradeReconciliation, error) {
	q.claims++
	if q.claims > 1 {
		return nil, nil
	}
	return q.job, nil
}

func (q *reconciliationQueue) ReleaseUpgradeReconciliation(_ context.Context, j *domain.UpgradeReconciliation) error {
	if j != q.job {
		return domain.ErrProductRequest
	}
	q.releases++
	return q.releaseErr
}

func (q *reconciliationQueue) RecordUpgradeDocument(ctx context.Context, j *domain.UpgradeReconciliation, p domain.UpgradeProgress) error {
	if q.recordErr != nil {
		return q.recordErr
	}
	return q.reconcileStore.RecordUpgradeDocument(ctx, j, p)
}

func TestUpgradeReconciliationBatch(t *testing.T) {
	s, p, _ := productService(t)
	job := &domain.UpgradeReconciliation{Owner: p.User, Tenant: p.Tenant, Control: p.Control, Documents: []domain.UpgradeTarget{{ID: "item", Asset: "invalid"}}}
	broken := errors.New("database offline")
	for _, tc := range []struct {
		name                        string
		read, record, release, want error
		claims, releases            int
	}{
		{"success", nil, nil, nil, nil, 2, 1},
		{"read", domain.SpaceRejection(503), nil, nil, domain.SpaceRejection(503), 1, 1},
		{"write", nil, broken, nil, broken, 1, 1},
		{"lost on write", nil, domain.ErrLifecycleLease, nil, nil, 2, 1},
		{"lost on release", nil, nil, domain.ErrLifecycleLease, nil, 2, 1},
		{"failed release", nil, nil, broken, broken, 1, 1},
		{"cancel", context.Canceled, nil, nil, context.Canceled, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q := &reconciliationQueue{job: job, recordErr: tc.record, releaseErr: tc.release}
			s.Store = q
			s.ProductJSON = func(ctx context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
				if _, ok := ctx.Deadline(); !ok || g.Operation != "listLogicalDocuments" {
					t.Fatal(g.Operation)
				}
				if tc.read == context.Canceled {
					cancel()
				}
				return domain.Object{"data": []any{}}, tc.read
			}
			if err := s.RunUpgradeReconciliation(ctx, 2); !errors.Is(err, tc.want) || q.claims != tc.claims || q.releases != tc.releases {
				t.Fatal(err, q.claims, q.releases)
			}
			if tc.read == nil && tc.record == nil && (len(q.events) != 1 || q.events[0].Finished || q.events[0].Failure == "") {
				t.Fatal(q.events)
			}
		})
	}
}

func TestUpgradeReconciliationAssetFallback(t *testing.T) {
	s, p, remote := productService(t)
	job := &domain.UpgradeReconciliation{Tenant: p.Tenant, Owner: p.User, Control: p.Control}
	logical, asset := uuid.NewString(), uuid.NewString()
	item := domain.UpgradeTarget{ID: "one", Asset: asset, Enabled: true}
	current := domain.Object{"id": logical, "knowledgeSpaceId": remote, "active": nil, "createdAt": initialAt, "updatedAt": initialAt, "status": "pending", "rowVersion": 1, "userMetadata": domain.Object{}, "title": "test", "enabled": false}
	var calls []string
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		calls = append(calls, g.Operation)
		switch g.Operation {
		case "getDocument":
			return domain.Object{"id": asset, "knowledgeSpaceId": remote, "mimeType": "text/plain", "objectKey": "k", "metadata": domain.Object{}, "version": 2, "createdAt": initialAt, "filename": "a.txt", "sizeBytes": 4, "parserStatus": "pending", "sha256": "sha"}, nil
		case "resolveDocumentReference":
			if c.Query["documentAssetId"] != asset || c.Query["documentAssetVersion"] != "2" {
				t.Fatal(c)
			}
			return domain.Object{"documentId": logical, "revision": 4}, nil
		case "getLogicalDocument":
			return current, nil
		case "updateLogicalDocumentAvailability", "updateDocumentMetadata":
			return nil, domain.SpaceRejection(409)
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	q := &reconciliationQueue{recordErr: domain.ErrLifecycleLease}
	s.Store = q
	if err := s.applyUpgradeDocument(t.Context(), job, p, item, nil); err != domain.ErrLifecycleLease || len(calls) != 2 {
		t.Fatal(err, calls)
	}
	q.recordErr = nil
	if err := s.applyUpgradeDocument(t.Context(), job, p, item, nil); err != nil || len(q.events) != 2 || q.events[0].Logical != logical || q.events[1].Available || q.events[1].Finished || q.events[1].Failure != "The document availability could not be restored" {
		t.Fatal(err, q.events, calls)
	}
	// A later metadata conflict must not reapply the old availability.
	q.events = nil
	item.Logical, item.Applied = logical, true
	item.Metadata = domain.Object{"time": 0}
	job.Config = domain.Object{"metadata_fields": []any{domain.Object{"name": "time", "type": "time"}}}
	if err := s.applyUpgradeDocument(t.Context(), job, p, item, nil); err != nil || len(q.events) != 1 || q.events[0].Finished || q.events[0].Failure != "The document metadata could not be restored" || calls[len(calls)-1] != "updateDocumentMetadata" {
		t.Fatal(err, q.events, calls)
	}
}
