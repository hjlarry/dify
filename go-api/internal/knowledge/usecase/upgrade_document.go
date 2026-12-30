package usecase

import (
	"context"
	"strconv"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (s *Service) stageUpgradeFile(ctx context.Context, j domain.UpgradeStep) (string, error) {
	if j.Staged != "" {
		return j.Staged, nil
	}
	stage, err := s.StageDocument(ctx, domain.Scope{Tenant: j.Tenant, Account: j.Owner}, func(limit int64) (domain.SpaceUpload, error) {
		f, err := s.Files.Store.Upload(ctx, j.Tenant, j.File)
		if err != nil {
			return domain.SpaceUpload{}, err
		}
		if f.Size > limit {
			return domain.SpaceUpload{}, domain.SpaceRejection(413)
		}
		b, err := s.Files.Bytes(ctx, f)
		return domain.SpaceUpload{Filename: f.Name, ContentType: f.Media, Body: b}, err
	})
	if err != nil {
		return "", err
	}
	// On an ambiguous database error the stage might already be committed.
	// Its normal expiry handles an orphan without deleting an adopted file.
	return stage.ID, s.Store.RememberUpgradeStage(ctx, j, stage.ID)
}

func (s *Service) submitUpgradeDocument(ctx context.Context, j domain.UpgradeStep) domain.UpgradeOutcome {
	if j.Item == "" {
		return domain.UpgradeOutcome{Next: "migrating_access"}
	}
	if j.File == "" {
		return domain.UpgradeFailure("Legacy upload document has no source file reference")
	}
	if j.Control == "" || j.SpaceState != "active" {
		return domain.UpgradeFailure("Upgrade Space is not active")
	}
	stage, err := s.stageUpgradeFile(ctx, j)
	if err != nil {
		return domain.UpgradeFailure("Legacy source file is unavailable")
	}
	t := ConsoleProduct(j.Tenant, j.Owner, j.Control)
	row, err := s.ClaimStagedDocument(ctx, t, domain.Object{"upload_id": stage})
	if err != nil {
		return domain.UpgradeOutcome{Failure: stageFailure(err), Reason: "KnowledgeFS document upload failed"}
	}
	asset := productText(row, "document_asset_id")
	id, err := s.resolveUpgradeDocument(ctx, t, asset)
	if err != nil {
		return domain.UpgradeFailure("KnowledgeFS document reference could not be resolved")
	}
	return domain.UpgradeOutcome{Asset: asset, Document: id, Compilation: productText(row, "compilation_job_id")}
}

func (s *Service) resolveUpgradeDocument(ctx context.Context, t ProductTarget, asset string) (string, error) {
	if uuid.Validate(asset) != nil {
		return "", domain.ErrRetrieval
	}
	doc, err := s.ReadProduct(ctx, t, "getDocument", asset, domain.ProductCall{}, "DocumentResponse")
	if err != nil {
		return "", err
	}
	if doc["id"] != asset {
		return "", domain.ErrRetrieval
	}
	version := strconv.FormatInt(spaceMetadataRevision(doc["version"]), 10)
	call := domain.ProductCall{Query: map[string]string{"documentAssetId": asset, "documentAssetVersion": version}}
	result, err := s.ReadProduct(ctx, t, "resolveDocumentReference", "", call, "ResolvedDocumentReferenceResponse")
	if err != nil {
		return "", err
	}
	id := productText(result, "document_id")
	if uuid.Validate(id) != nil {
		return "", domain.ErrRetrieval
	}
	return id, nil
}
