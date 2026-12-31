package usecase

import (
	"bytes"
	"context"
	"crypto/sha3"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"os"
	"slices"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	files "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

var (
	errInvalidAgentPackage = identity.Reject(400, "invalid_roster_agent_package", "The Roster Agent package is invalid.")
	errAgentPackageSize    = identity.Reject(413, "roster_agent_package_too_large", "The Roster Agent package exceeds the size limit.")
	errAgentPackageWrite   = identity.Reject(503, "roster_agent_package_resource_unavailable", "The Roster Agent package resources could not be stored.")
	errAgentPackageImport  = identity.Reject(500, "roster_agent_package_import_failed", "The Roster Agent package could not be imported.")
)

// Validate every filename and per-type limit before the first storage write.
func packageFiles(a *dsl.AgentArchive, limits files.UploadLimits) ([]domain.PackageFile, error) {
	p, err := a.Document.Package()
	if err != nil {
		return nil, errInvalidAgentPackage
	}
	plan, err := p.PlanAttachments(a.Assets)
	if err != nil {
		return nil, errInvalidAgentPackage
	}
	if err = validateResources(&a.ArchiveResources, plan, limits); err != nil {
		return nil, err
	}
	return plan, nil
}

func validateResources(a *dsl.ArchiveResources, plan []domain.PackageFile, limits files.UploadLimits) error {
	for i := range plan {
		f := &plan[i]
		size, digest := a.ResourceInfo(f.Asset.ID)
		if size < 0 || size > math.MaxInt32 {
			return errAgentPackageSize
		}
		f.Size = size
		switch f.Kind {
		case "skill":
			f.Hash, f.Invalid = digest, a.InvalidSkills[f.Asset.ID]
		case "upload_file", "tool_file":
			if size > int64(limits.SizeLimit(files.FileKind(f.Extension)))<<20 || f.Extension != "" && slices.Contains(limits.Blocked, f.Extension) {
				return errInvalidAgentPackage
			}
		}
	}
	return nil
}

func (s *Service) stagePackageFile(ctx context.Context, tenant string, a *dsl.ArchiveResources, f *domain.PackageFile) error {
	if f.Invalid != "" {
		return nil
	}
	if s.PackageStorage == nil {
		return errAgentPackageWrite
	}
	if f.Kind == "skill" {
		var b bytes.Buffer
		if err := a.CopyAsset(&b, f.Asset.ID); err != nil {
			return errInvalidAgentPackage
		}
		normalized, err := s.PackageLimits.Skill.AgentArchive(b.Bytes(), f.Asset.Path, f.Asset.Name)
		if err != nil {
			var fail *skill.Failure
			if !errors.As(err, &fail) {
				return errInvalidAgentPackage
			}
			f.Invalid = fail.Code
			return nil
		}
		f.Description, f.Hash, f.Size = normalized.Description, normalized.Hash, int64(len(normalized.Data))
		f.Allocate(tenant)
		if err = blob.SaveGenerated(ctx, s.PackageStorage, f.Key, normalized.Data); err != nil {
			return errAgentPackageWrite
		}
		return nil
	}
	tmp, err := os.CreateTemp("", "dify-import-")
	if err != nil {
		return errAgentPackageWrite
	}
	defer func() { _ = temporaryPackage{tmp}.Close() }()
	var dst io.Writer = tmp
	digest := sha3.New256()
	if f.IsUpload() {
		dst = io.MultiWriter(tmp, digest)
	}
	if err = a.CopyAsset(dst, f.Asset.ID); err != nil {
		if errors.Is(err, dsl.ErrPackage) {
			return errInvalidAgentPackage
		}
		return errAgentPackageWrite
	}
	if f.IsUpload() {
		f.Hash = hex.EncodeToString(digest.Sum(nil))
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		return errAgentPackageWrite
	}
	if f.ID == "" {
		f.Allocate(tenant)
	}
	if err = blob.SaveGeneratedFrom(ctx, s.PackageStorage, f.Key, tmp); err != nil {
		return errAgentPackageWrite
	}
	return nil
}

func (s *Service) importAgentPackage(ctx context.Context, sc domain.Scope, a *dsl.AgentArchive, opts domain.ImportOptions) (domain.ImportResult, error) {
	result := domain.NewImport("")
	if opts.Target != "" || opts.ListMode != "" && opts.ListMode != "agent" {
		return result, errInvalidAgentPackage
	}
	if err := s.CheckCreation(ctx, sc.Tenant); err != nil {
		return result, err
	}
	if err := s.filterImportSite(ctx, sc.Tenant, a.Document.Site); err != nil {
		return result, err
	}
	plan, err := packageFiles(a, s.PackageUploads)
	if err != nil {
		return result, err
	}
	defer func() {
		if result.AppID == nil {
			s.Apps.DiscardPackageFiles(ctx, sc, plan)
		}
	}()
	for i := range plan {
		if err = s.stagePackageFile(ctx, sc.Tenant, &a.ArchiveResources, &plan[i]); err != nil {
			return result, err
		}
	}
	result.Warnings, err = a.Document.InstallAttachments(plan)
	if err != nil {
		return result, errInvalidAgentPackage
	}
	if result.Warnings == nil {
		result.Warnings = []domain.View{}
	}
	in, err := a.Document.PrepareImport(opts, true)
	if err != nil {
		return result, errInvalidAgentPackage
	}
	in.Files = plan
	result, err = s.importAgent(ctx, sc, in, a.Document.Dependencies, result)
	return result, err
}

func (s *Service) stageAppFiles(ctx context.Context, sc domain.Scope, doc *domain.Document, archive *dsl.AppArchive) ([]domain.View, error) {
	a := &archive.ArchiveResources
	if err := validateResources(a, doc.Files, s.PackageUploads); err != nil {
		return nil, err
	}
	for i := range doc.Files {
		if err := s.stagePackageFile(ctx, sc.Tenant, a, &doc.Files[i]); err != nil {
			return nil, err
		}
	}
	warnings, err := doc.InstallAppFiles()
	if err != nil {
		return nil, errInvalidAgentPackage
	}
	return warnings, nil
}
