package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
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

type upgradeFiles struct {
	deploymentFiles
	original domain.Upload
}

func (f *upgradeFiles) Upload(_ context.Context, tenant, id string) (domain.Upload, error) {
	if tenant != f.original.Tenant || id != f.original.ID {
		return domain.Upload{}, domain.ErrFile
	}
	return f.original, nil
}

type upgradeStages struct {
	creationStore
	file              domain.Upload
	stage, remembered string
}

func (s *upgradeStages) StageUpload(_ context.Context, file domain.Upload, digest string) (domain.StagedUpload, error) {
	s.file = file
	s.stage = uuid.NewString()
	return domain.StagedUpload{StageKey: domain.StageKey{ID: s.stage}}, nil
}

func (s *upgradeStages) RememberUpgradeStage(_ context.Context, j domain.UpgradeStep, id string) error {
	s.remembered = id
	return domain.ErrLifecycleLease
}

func TestUpgradeFileAdoption(t *testing.T) {
	ctx := t.Context()
	s, p, _ := productService(t)
	store := &upgradeStages{}
	s.Store = store
	j := domain.UpgradeStep{Item: uuid.NewString(), Tenant: p.Tenant, Owner: p.User, Control: p.Control, SpaceState: "active"}
	files := &upgradeFiles{}
	files.owner = domain.DeploymentUser{User: p.User, Tenant: p.Tenant}
	s.Files = Files{Store: files, Objects: blob.Local{Root: t.TempDir()}, Limits: domain.UploadLimits{Knowledge: 1}}
	if out := s.submitUpgradeDocument(ctx, j); out.Failure == "" {
		t.Fatal("missing upload", out)
	}
	j.File = uuid.NewString()
	if out := s.submitUpgradeDocument(ctx, j); out.Failure == "" {
		t.Fatal("unavailable source", out)
	}
	files.original = domain.Upload{Tenant: p.Tenant, ID: j.File, Key: "upload_files/" + p.Tenant + "/a.txt", Name: "a.txt", Size: 2 << 20}
	if _, err := s.stageUpgradeFile(ctx, j); !errors.Is(err, domain.SpaceRejection(413)) {
		t.Fatal(err)
	}
	files.original.Size = 4
	if _, err := s.stageUpgradeFile(ctx, j); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
	if err := blob.SaveGenerated(ctx, s.Files.Objects, files.original.Key, []byte("test")); err != nil {
		t.Fatal(err)
	}
	// Loss of the worker lease can race the commit of a stage adoption.
	// A second cleanup here could delete a file another worker now owns.
	stage, err := s.stageUpgradeFile(ctx, j)
	if !errors.Is(err, domain.ErrLifecycleLease) || stage == "" || stage != store.remembered || stage != store.stage || store.file.Key == files.original.Key {
		t.Fatal(stage, err, store)
	}
	for _, f := range []domain.Upload{files.original, store.file} {
		if data, err := s.Files.Bytes(ctx, f); err != nil || string(data) != "test" {
			t.Fatal(f, err)
		}
	}
	j.Staged = stage
	j.SpaceState = "deleted"
	if out := s.submitUpgradeDocument(ctx, j); out.Failure == "" {
		t.Fatal("inactive target", out)
	}
}
