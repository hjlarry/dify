package usecase

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) ClaimStagedDocument(ctx context.Context, t ProductTarget, raw domain.Object) (domain.Object, error) {
	body, err := productPayload("DocumentStagedUploadPayload", raw)
	if err != nil {
		return nil, productValidation("DocumentStagedUploadPayload", raw)
	}
	id, err := uuid.Parse(productText(body, "upload_id"))
	if err != nil || uuid.Validate(t.Control) != nil {
		return nil, domain.ErrStageMissing
	}
	if t.Channel != "interactive" || t.Role != "account" || s.ProductJSON == nil {
		return nil, domain.ErrProductOperation
	}
	key := domain.StageKey{Tenant: t.Tenant, Account: t.User, ID: id.String()}
	var row domain.StagedUpload
	err = s.Store.WithStageClaim(ctx, key, func(ctx context.Context) error {
		var err error
		row, err = s.Store.BeginStageClaim(ctx, key, t.Control)
		if err != nil || row.Status == "claimed" {
			return err
		}
		row, err = s.runStageClaim(ctx, t, row)
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if update := s.Store.FailStage(cleanup, row, stageFailure(err)); update != nil {
				slog.WarnContext(cleanup, "failed to persist staged document claim failure", "upload_id", key.ID)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return domain.Object{"status": "accepted", "upload_id": row.ID, "document_asset_id": row.Asset, "compilation_job_id": row.Job}, nil
}

func stageFailure(err error) string {
	switch {
	case errors.Is(err, domain.ErrStageConflict):
		return "KnowledgeFSStagedUploadConflictError"
	case errors.Is(err, domain.ErrStageInvalid):
		return "KnowledgeFSStagedUploadInvalidError"
	case errors.Is(err, domain.ErrStageMissing):
		return "KnowledgeFSStagedUploadNotFoundError"
	case errors.Is(err, domain.ErrSpaceStorage):
		return "KnowledgeFSObjectStorageError"
	case errors.Is(err, domain.ErrSpaceChecksum), errors.Is(err, domain.ErrSpaceCorrupt):
		return "KnowledgeFSObjectStorageInvalidInputError"
	case errors.Is(err, domain.ErrProductAccess):
		return "KnowledgeFSAccessDeniedError"
	default:
		return "KnowledgeFSOperationUnavailableError"
	}
}
func (s *Service) runStageClaim(ctx context.Context, t ProductTarget, u domain.StagedUpload) (domain.StagedUpload, error) {
	if u.Session == "" {
		grant, err := s.productGrant(ctx, t, "createUploadSession", "")
		if err != nil {
			return u, err
		}
		body := domain.Object{"checksumSha256Base64": u.Checksum, "contentType": u.Media, "expectedSizeBytes": u.Size, "fileName": u.Name, "idempotencyKey": "staged-upload:" + u.ID}
		out, err := s.readProduct(ctx, grant, domain.ProductCall{Payload: body}, "UploadSessionCreateResponse")
		if err != nil {
			return u, err
		}
		session, _ := out["session"].(domain.Object)
		if session["mode"] == "multipart" {
			return u, domain.ErrStageInvalid
		}
		// Save the remote session before touching its object, even if the
		// client disconnected while KnowledgeFS was creating the session.
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		prepared, err := s.Store.PrepareStage(persist, u, grant.Space, productText(session, "id"))
		cancel()
		if err != nil {
			return u, err
		}
		u = prepared
	}
	if u.Remote == "" {
		return u, domain.ErrStageConflict
	}
	if err := s.Files.adoptStage(ctx, u); err != nil {
		return u, err
	}
	t.remote = u.Remote
	cmd := ProductWrite{Operation: "completeUploadSession", Input: "UploadSessionCompletePayload", Reply: "UploadSessionMutationResponse"}
	out, err := s.WriteProduct(ctx, t, cmd, u.Session, domain.Object{}, domain.ProductCall{})
	if err != nil {
		return u, err
	}
	session, _ := out["session"].(domain.Object)
	if session["status"] != "completed" {
		return u, domain.ErrStageConflict
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.Store.FinishStage(persist, u, productText(session, "document_asset_id"), productText(session, "compilation_job_id"))
}

// The v2 sidecar points at the original tenant upload. Reopening a session
// must never replace a different document, even one of exactly the same size.
func (f Files) adoptStage(ctx context.Context, u domain.StagedUpload) error {
	obj := domain.SpaceObject{Key: sessionObjectKey(u.Tenant, u.Remote, u.Session), Source: u.Key, Size: u.Size, Checksum: u.Checksum, ContentType: &u.Media,
		Metadata: map[string]string{"tenant_id": u.Tenant, "knowledge_space_id": u.Remote, "upload_session_id": u.Session, "checksum_sha256_base64": u.Checksum}}
	sidecar, err := obj.Sidecar()
	if err != nil {
		return err
	}
	if err = f.verifyUploadBytes(ctx, obj); err != nil {
		return err
	}
	existing, err := f.SpaceObject(ctx, obj.Key)
	if err == nil {
		encoded, err := existing.Sidecar()
		if err != nil || !bytes.Equal(encoded, sidecar) {
			return domain.ErrStageConflict
		}
		return nil
	}
	if !errors.Is(err, domain.ErrSpaceObjectMissing) {
		return err
	}
	// Install the record before its visibility marker. An interrupted attempt
	// may have left this exact sidecar behind without a marker.
	path := domain.SpaceSidecarPath(obj.Key)
	if err := f.Objects.Create(ctx, path, sidecar); err != nil {
		current, err := f.Objects.Read(ctx, path, 512<<10)
		if err != nil {
			return domain.ErrSpaceStorage
		}
		if !bytes.Equal(current, sidecar) {
			return domain.ErrStageConflict
		}
	}
	if err := f.Objects.Create(ctx, domain.SpaceObjectRoot+obj.Key, []byte{}); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return domain.ErrStageConflict
		}
		return domain.ErrSpaceStorage
	}
	return nil
}
