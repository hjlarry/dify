package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type interruptedClaim struct {
	upgradeDocumentStore
	failure string
}

func (c *interruptedClaim) FailStage(ctx context.Context, u domain.StagedUpload, code string) error {
	if ctx.Err() != nil || u.ID != c.row.ID {
		return domain.ErrStageMissing
	}
	c.failure = code
	return nil
}

func (c *interruptedClaim) PrepareStage(ctx context.Context, u domain.StagedUpload, remote, session string) (domain.StagedUpload, error) {
	if ctx.Err() != nil || u.ID != c.row.ID || session == "" || remote == "" {
		return u, domain.ErrStageMissing
	}
	c.row.Session = session
	c.row.Remote = remote
	return c.row, nil
}

func TestSpaceClaimInterruption(t *testing.T) {
	s, p, remote := productService(t)
	s.Files.Objects = blob.Local{Root: t.TempDir()}
	session := uuid.NewString()
	claim := &interruptedClaim{}
	claim.row = domain.StagedUpload{StageKey: domain.StageKey{Tenant: p.Tenant, Account: p.User, ID: uuid.NewString()}, Key: "upload_files/" + p.Tenant + "/a.md", Name: "a.md", Media: "text/markdown", Size: 4, Checksum: "Iw2DWNyOiJC0xY3utikS7i8gNXrpKlzIYbmOaP4xrLU=", Control: p.Control}
	s.Store = claim
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mode := "multipart"
	var create, complete int
	s.ProductJSON = func(_ context.Context, g domain.SpaceGrant, call domain.ProductCall) (any, error) {
		if g.Operation == "createUploadSession" {
			create++
			if call.Payload.(domain.Object)["idempotencyKey"] != "staged-upload:"+claim.row.ID {
				t.Fatal(call.Payload)
			}
			if mode != "multipart" {
				cancel()
			}
		} else if g.Operation == "completeUploadSession" {
			complete++
		} else {
			t.Fatal(g.Operation)
		}
		return domain.Object{"session": domain.Object{"id": session, "mode": mode, "status": "ready", "expectedSizeBytes": 4, "expiresAt": 120}}, nil
	}
	attempt := func(ctx context.Context, want error, reason string) {
		t.Helper()
		claim.failure = ""
		out, err := s.ClaimStagedDocument(ctx, p, domain.Object{"upload_id": claim.row.ID})
		if !errors.Is(err, want) || out != nil || claim.failure != reason {
			t.Fatal(err, out, claim.failure)
		}
	}
	attempt(ctx, domain.ErrStageInvalid, "KnowledgeFSStagedUploadInvalidError")
	if claim.row.Session != "" {
		t.Fatal("multipart session adopted")
	}
	mode = "small_fallback"
	// A disconnect after session creation must preserve the adoptable ID
	// even though no local bytes have been published yet.
	if out, err := s.ClaimStagedDocument(ctx, p, domain.Object{"upload_id": claim.row.ID}); err == nil || out != nil || claim.row.Session != session || claim.row.Remote != remote || claim.failure == "" {
		t.Fatal(out, err, claim)
	}
	if err := s.Files.Objects.Create(t.Context(), claim.row.Key, []byte("xxxx")); err != nil {
		t.Fatal(err)
	}
	attempt(t.Context(), domain.ErrSpaceChecksum, "KnowledgeFSObjectStorageInvalidInputError")
	if err := s.Files.Objects.Replace(t.Context(), claim.row.Key, []byte("body")); err != nil {
		t.Fatal(err)
	}
	attempt(t.Context(), domain.ErrStageConflict, "KnowledgeFSStagedUploadConflictError")
	if create != 2 || complete != 1 {
		t.Fatal("retry started a second session", create, complete)
	}
}
