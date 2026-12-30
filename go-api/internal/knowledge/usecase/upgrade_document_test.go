package usecase

import (
	"context"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"testing"
)

type upgradeDocumentStore struct {
	creationStore
	row domain.StagedUpload
}

func (s upgradeDocumentStore) WithStageClaim(ctx context.Context, key domain.StageKey, fn func(context.Context) error) error {
	if key != s.row.StageKey {
		return domain.ErrStageMissing
	}
	return fn(ctx)
}
func (s upgradeDocumentStore) BeginStageClaim(_ context.Context, key domain.StageKey, control string) (domain.StagedUpload, error) {
	if key != s.row.StageKey || control != s.row.Control {
		return domain.StagedUpload{}, domain.ErrStageMissing
	}
	return s.row, nil
}
func TestUpgradeDocumentResume(t *testing.T) {
	s, p, remote := productService(t)
	stage := domain.StagedUpload{StageKey: domain.StageKey{ID: uuid.NewString(), Account: p.User, Tenant: p.Tenant}, Control: p.Control, Status: "claimed", Asset: uuid.NewString(), Job: uuid.NewString()}
	s.Store = upgradeDocumentStore{row: stage}
	j := domain.UpgradeStep{Item: uuid.NewString(), Tenant: p.Tenant, Owner: p.User, Control: p.Control, SpaceState: "active", File: uuid.NewString(), Staged: stage.ID}
	doc, id := uuid.NewString(), stage.Asset
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, c domain.ProductCall) (any, error) {
		switch g.Operation {
		case "getDocument":
			if g.Resource != stage.Asset {
				t.Fatal(g.Resource)
			}
			return domain.Object{"id": id, "knowledgeSpaceId": remote, "mimeType": "text/plain", "objectKey": "k", "metadata": domain.Object{}, "version": 12, "createdAt": initialAt, "filename": "a.txt", "sizeBytes": 4, "parserStatus": "pending", "sha256": "sha"}, nil
		case "resolveDocumentReference":
			if c.Query["documentAssetId"] != stage.Asset || c.Query["documentAssetVersion"] != "12" {
				t.Fatal(c)
			}
			return domain.Object{"documentId": doc, "revision": 4}, nil
		}
		t.Fatal(g.Operation)
		return nil, nil
	}
	if v := s.submitUpgradeDocument(t.Context(), j); v.Asset != stage.Asset || v.Compilation != stage.Job || v.Document != doc {
		t.Fatal(v)
	}
	id = uuid.NewString()
	if v := s.submitUpgradeDocument(t.Context(), j); v.Failure == "" {
		t.Fatal(v)
	}
	j.Item = ""
	if v := s.submitUpgradeDocument(t.Context(), j); v.Next != "migrating_access" {
		t.Fatal(v)
	}
}
