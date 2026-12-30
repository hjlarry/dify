package usecase

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	skill "github.com/langgenius/dify/go-api/internal/skill/domain"
)

type AppExportOptions struct {
	WorkflowID, VersionID string
	YAML, IncludeSecret   bool
}

type AppExport struct {
	YAML     string
	Filename string
	Archive  io.ReadCloser
	Size     int64
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func packageFilename(name, fallback string) string {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" {
		slug = fallback
	}
	return slug[:min(len(slug), 80)] + ".ifpkg"
}

// Resolve the public roster identity before checking the Agent permission.
// The package read revalidates the same app and Agent after the RBAC call.
func (s *Service) AuthorizeExport(ctx context.Context, sc domain.Scope, publish bool) (domain.Scope, error) {
	mode, err := s.Apps.ConsoleMode(ctx, sc)
	if errors.Is(err, domain.ErrConsoleApp) {
		return sc, domain.ErrMissing
	}
	if err != nil {
		return sc, err
	}
	if mode != "agent" {
		return s.Authorize(ctx, sc.App, "app_import_export_dsl", false)
	}
	sc.Agent, err = s.Apps.RosterAgentForApp(ctx, sc)
	if err != nil {
		return sc, err
	}
	scene := "agent_import_export_dsl"
	if publish {
		scene = "agent_release_and_version"
	}
	return sc, s.AgentAccess(ctx, sc, scene, true)
}

func (s *Service) ExportApp(ctx context.Context, sc domain.Scope, opts AppExportOptions) (AppExport, error) {
	if opts.VersionID != "" {
		if sc.Agent == "" {
			return AppExport{}, domain.Invalid("version_id is only available for Agent Apps")
		}
		if err := s.requireAgentHistory(ctx, sc.Tenant); err != nil {
			return AppExport{}, err
		}
	}
	if sc.Agent != "" {
		return s.exportAgentPackage(ctx, sc, opts)
	}
	if opts.YAML {
		_, data, err := s.Export(ctx, sc, opts.WorkflowID, opts.IncludeSecret)
		if err != nil {
			return AppExport{}, err
		}
		return AppExport{YAML: string(data)}, nil
	}
	src, err := s.Apps.ReadAppPackage(ctx, sc, opts.WorkflowID, opts.IncludeSecret)
	if err != nil {
		return AppExport{}, err
	}
	for _, agent := range src.Agents {
		if err = s.resolveLegacySkills(ctx, agent.WorkspaceSkills); err != nil {
			return AppExport{}, packageExportError(err)
		}
	}
	doc, assets, err := src.Collect()
	if err != nil {
		return AppExport{}, packageExportError(err)
	}
	if err = s.prepareExport(ctx, sc, &doc, opts.IncludeSecret); err != nil {
		return AppExport{}, err
	}
	return spoolPackage(packageFilename(doc.App.Name, "app"), func(dst io.Writer) error {
		return s.PackageLimits.WriteAppPackage(ctx, dst, doc, assets, s.PackageStorage)
	})
}

func (s *Service) resolveLegacySkills(ctx context.Context, skills []domain.PackageSkill) error {
	for i, item := range skills {
		if !item.Legacy {
			continue
		}
		if s.PackageStorage == nil {
			return dsl.ErrPackage
		}
		r, size, err := s.PackageStorage.Stream(ctx, item.Key)
		if err != nil {
			return err
		}
		limit := s.PackageLimits.Skill.Archive
		if size > limit {
			r.Close()
			return dsl.ErrAgentSize
		}
		data, err := io.ReadAll(io.LimitReader(r, limit+1))
		r.Close()
		if err != nil {
			return err
		}
		if int64(len(data)) > limit {
			return dsl.ErrAgentSize
		}
		b := skill.Binding{Name: item.Name, Display: item.DisplayName, Description: item.Description}
		b.ReadLegacy(data, s.PackageLimits.Skill)
		skills[i].Name, skills[i].DisplayName, skills[i].Description = b.Name, b.Display, b.Description
	}
	return nil
}

func packageExportError(err error) error {
	if errors.Is(err, dsl.ErrAgentSize) {
		return identity.Reject(413, "roster_agent_package_too_large", "The Roster Agent package exceeds the size limit.")
	}
	var cause *identity.Rejection
	message := "The Roster Agent package could not be exported."
	if errors.As(err, &cause) && cause.Status == 400 {
		message = cause.Message
	}
	return identity.Reject(500, "roster_agent_package_export_failed", message)
}

func (s *Service) exportAgentPackage(ctx context.Context, sc domain.Scope, opts AppExportOptions) (AppExport, error) {
	src, err := s.Apps.ReadAgentPackage(ctx, sc, opts.VersionID, !opts.YAML)
	if err != nil {
		return AppExport{}, err
	}
	var assets *domain.AgentAssets
	if !opts.YAML {
		assets = &domain.AgentAssets{}
		if err = s.resolveLegacySkills(ctx, src.WorkspaceSkills); err != nil {
			return AppExport{}, packageExportError(err)
		}
	}
	doc, err := src.Document(assets)
	if err != nil {
		return AppExport{}, packageExportError(err)
	}
	p, err := doc.Package()
	if err != nil {
		return AppExport{}, packageExportError(err)
	}
	ids, err := p.PluginIDs()
	if err != nil {
		return AppExport{}, packageExportError(err)
	}
	if len(ids) > 0 {
		doc.Dependencies, err = s.Plugins.InstalledPlugins(ctx, sc.Tenant, ids)
		if err != nil {
			return AppExport{}, err
		}
		if doc.Dependencies == nil {
			doc.Dependencies = []map[string]any{}
		}
	}
	if opts.YAML {
		data, err := dsl.Encode(doc)
		if err != nil {
			return AppExport{}, packageExportError(err)
		}
		return AppExport{YAML: string(data)}, nil
	}
	return spoolPackage(packageFilename(src.Metadata.Name, "agent"), func(dst io.Writer) error {
		return s.PackageLimits.WriteAgentPackage(ctx, dst, doc, *assets, s.PackageStorage)
	})
}

func spoolPackage(filename string, write func(io.Writer) error) (AppExport, error) {
	// Finish the size and digest checks before sending headers or uploading
	// anything. The temporary file is private and removed on every exit.
	f, err := os.CreateTemp("", "dify-agent-*.ifpkg")
	if err != nil {
		return AppExport{}, packageExportError(err)
	}
	archive := temporaryPackage{File: f}
	var size int64
	if err = write(f); err == nil {
		if size, err = f.Seek(0, io.SeekCurrent); err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
	}
	if err != nil {
		archive.Close()
		return AppExport{}, packageExportError(err)
	}
	return AppExport{Filename: filename, Archive: archive, Size: size}, nil
}

type temporaryPackage struct{ *os.File }

func (f temporaryPackage) Close() error { return errors.Join(f.File.Close(), os.Remove(f.Name())) }

var ErrCreatorsDisabled = errors.New("Creators Platform features are not enabled")

func (s *Service) PublishToCreators(ctx context.Context, sc domain.Scope) (string, error) {
	sc, err := s.AuthorizeExport(ctx, sc, true)
	if err != nil {
		return "", err
	}
	if !s.Auth.Config.Creators {
		return "", ErrCreatorsDisabled
	}
	if s.Creators == nil {
		return "", errors.New("creators platform unavailable")
	}
	artifact, err := s.ExportApp(ctx, sc, AppExportOptions{})
	if err != nil {
		return "", err
	}
	defer artifact.Archive.Close()
	claim, err := s.Creators.Upload(ctx, artifact.Filename, artifact.Archive, artifact.Size)
	if err != nil {
		return "", err
	}
	var code string
	if client := s.Auth.Config.CreatorsOAuthClient; client != "" {
		code, err = s.Auth.AuthorizeProvider(ctx, client, sc.Account)
		if err != nil {
			return "", err
		}
	}
	return s.Creators.RedirectURL(claim, code), nil
}
