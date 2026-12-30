package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"path"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type SpaceStaging interface {
	StageUpload(context.Context, domain.Upload, string) (domain.StagedUpload, error)
	AbortStage(context.Context, domain.StageKey) (domain.StageRelease, error)
	ExpireStages(context.Context, int32) (int, []domain.StageRelease, error)
	ReleasedStages(context.Context, []string) error
	WithStageClaim(context.Context, domain.StageKey, func(context.Context) error) error
	BeginStageClaim(context.Context, domain.StageKey, string) (domain.StagedUpload, error)
	PrepareStage(context.Context, domain.StagedUpload, string, string) (domain.StagedUpload, error)
	FinishStage(context.Context, domain.StagedUpload, string, string) (domain.StagedUpload, error)
	FailStage(context.Context, domain.StagedUpload, string) error
}

// Staged documents use the KnowledgeFS file types independently of the
// extractors configured for legacy datasets. Ignore the browser's MIME type.
var stagedMedia = map[string]string{
	".csv":        "text/csv",
	".doc":        "application/msword",
	".docx":       "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".eml":        "message/rfc822",
	".epub":       "application/epub+zip",
	".htm":        "text/html",
	".html":       "text/html",
	".json":       "application/json",
	".jsonl":      "application/x-ndjson",
	".markdown":   "text/markdown",
	".md":         "text/markdown",
	".mdx":        "text/mdx",
	".msg":        "application/vnd.ms-outlook",
	".odt":        "application/vnd.oasis.opendocument.text",
	".pdf":        "application/pdf",
	".ppt":        "application/vnd.ms-powerpoint",
	".pptx":       "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".properties": "text/x-java-properties",
	".rtf":        "application/rtf",
	".text":       "text/plain",
	".txt":        "text/plain",
	".vtt":        "text/vtt",
	".xls":        "application/vnd.ms-excel",
	".xlsx":       "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".xml":        "application/xml",
}

func (s *Service) stageLimit(ctx context.Context, tenant string) (int, error) {
	limit := s.Files.Limits.Knowledge
	if s.Auth.Config.Edition == "CLOUD" {
		plan, err := s.Auth.SaaS.Subscription(ctx, tenant, true)
		if err != nil {
			return 0, err
		}
		if plan.Plan == "professional" || plan.Plan == "team" {
			limit = max(limit, s.Files.Limits.PaidKnowledge)
		}
	}
	return limit, nil
}
func (s *Service) StageDocument(ctx context.Context, a domain.Scope, read ReadSpaceUpload) (domain.StagedUpload, error) {
	var empty domain.StagedUpload
	limit, err := s.stageLimit(ctx, a.Tenant)
	if err != nil {
		return empty, err
	}
	if limit <= 0 {
		return empty, domain.SpaceRejection(413)
	}
	// The release upload_files.size column is a signed 32-bit integer.
	maxBytes := min(int64(min(limit, 2048))<<20, int64(math.MaxInt32))
	release, err := bufferedUploads.reserve(ctx, maxBytes)
	if err != nil {
		return empty, err
	}
	defer release()
	raw, err := read(maxBytes)
	if err != nil {
		return empty, err
	}
	if int64(len(raw.Body)) > maxBytes {
		return empty, domain.SpaceRejection(413)
	}
	name := strings.TrimSpace(raw.Filename)
	media := stagedMedia[strings.ToLower(path.Ext(name))]
	if media == "" || len(raw.Body) == 0 {
		return empty, domain.ErrStageInvalid
	}
	input := domain.FileInput{Name: name, Media: media, Data: raw.Body}
	files := s.Files
	files.Limits.File = limit
	if _, err := files.Limits.Prepare(input, false); err != nil {
		return empty, domain.ErrStageInvalid
	}
	f, err := files.Save(ctx, a, input, false)
	if err != nil {
		return empty, err
	}
	hash := sha256.Sum256(raw.Body)
	stage, err := s.Store.StageUpload(ctx, f, base64.StdEncoding.EncodeToString(hash[:]))
	if err != nil {
		return empty, errors.Join(err, files.Discard(ctx, f))
	}
	return stage, nil
}

func (s *Service) AbortStagedDocument(ctx context.Context, key domain.StageKey) error {
	release, err := s.Store.AbortStage(ctx, key)
	if err != nil || release.Key == "" {
		return err
	}
	return s.releaseStages(ctx, []domain.StageRelease{release})
}
func (s *Service) CleanupStagedDocuments(ctx context.Context, limit int) error {
	if limit < 1 || limit > 1000 {
		return domain.ErrProductRequest
	}
	_, release, err := s.Store.ExpireStages(ctx, int32(limit))
	if err != nil {
		return err
	}
	return s.releaseStages(ctx, release)
}

func (s *Service) releaseStages(ctx context.Context, release []domain.StageRelease) error {
	var removed []string
	for _, file := range release {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.Files.Objects.Remove(ctx, file.Key); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.WarnContext(ctx, "failed to release staged knowledge file", "upload_id", file.ID)
			continue
		}
		removed = append(removed, file.ID)
	}
	return s.Store.ReleasedStages(ctx, removed)
}
