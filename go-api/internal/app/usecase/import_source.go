package usecase

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
)

// Before reading an upload enforce legacy workspace roles. With RBAC the
// package manifest determines which permission(s) are required.
func (s *Service) CheckImportRole(ctx context.Context, sc domain.Scope) error {
	if s.Auth.Config.RBACEnabled {
		return nil
	}
	return s.AgentAccess(ctx, sc, "", true)
}

func (s *Service) requireImport(ctx context.Context, sc domain.Scope, kind string) error {
	const app = "app_import_export_dsl"
	const agent = "agent_import_export_dsl"
	if kind == "agent" {
		if err := s.AgentAccess(ctx, sc, "agent_create", true); err != nil {
			return err
		}
		return s.AgentAccess(ctx, sc, agent, true)
	}
	_, err := s.Authorize(ctx, "", app, false)
	if kind == "url" && errors.Is(err, domain.ErrForbidden) {
		return s.AgentAccess(ctx, sc, agent, true)
	}
	return err
}

func (s *Service) Import(ctx context.Context, scope domain.Scope, in Source) (domain.ImportResult, error) {
	result := domain.NewImport("")
	if in.Package != nil {
		return s.importPackage(ctx, scope, in, false)
	}
	switch in.Mode {
	case "yaml-content":
	case "template", "ifpkg-url", "yaml-url":
		target := in.URL
		agent := in.Mode != "yaml-url"
		if agent {
			var err error
			target, err = s.agentPackageURL(ctx, scope, in)
			if err != nil {
				return result, err
			}
		} else {
			if err := s.requireImport(ctx, scope, "url"); err != nil {
				return result, err
			}
			if target == "" {
				return result.Failed("yaml_url is required when import_mode is yaml-url"), nil
			}
		}
		tmp, err := os.CreateTemp("", "dify-source-")
		if err != nil {
			return result, errAgentPackageWrite
		}
		defer temporaryPackage{tmp}.Close()
		n, err := s.Remote.Download(ctx, target, tmp, max(s.PackageLimits.Bytes, dsl.MaxSize))
		if err != nil {
			if agent {
				if errors.Is(err, dsl.ErrSize) {
					return result, errAgentPackageSize
				}
				return result, errInvalidAgentPackage
			}
			return result.Failed(err.Error()), nil
		}
		if agent || readZipHeader(tmp) {
			in.Package, in.PackageSize = tmp, n
			return s.importPackage(ctx, scope, in, agent)
		}
		if n > dsl.MaxSize {
			return result.Failed(dsl.ErrSize.Error()), nil
		}
		data, err := io.ReadAll(io.NewSectionReader(tmp, 0, n))
		if err != nil {
			return result, errAgentPackageWrite
		}
		in.YAML = string(data)
	default:
		return result.Failed("Invalid import_mode"), nil
	}
	return s.importYAML(ctx, scope, in.ImportOptions, in.YAML, result)
}

func readZipHeader(r io.ReaderAt) bool {
	var b [4]byte
	_, err := r.ReadAt(b[:], 0)
	return err == nil && string(b[:]) == "PK\x03\x04"
}

func (s *Service) importYAML(ctx context.Context, scope domain.Scope, opts domain.ImportOptions, yaml string, result domain.ImportResult) (domain.ImportResult, error) {
	if err := s.requireImport(ctx, scope, "dsl"); err != nil {
		return result, err
	}
	if yaml == "" {
		return result.Failed("yaml_content is required when import_mode is yaml-content"), nil
	}
	return s.apply(ctx, scope, domain.PendingImport{ImportOptions: opts, Content: yaml}, result, false)
}

func (s *Service) importPackage(ctx context.Context, sc domain.Scope, in Source, agentOnly bool) (domain.ImportResult, error) {
	result := domain.NewImport("")
	a, err := s.PackageLimits.ReadAgentPackage(ctx, in.Package, in.PackageSize)
	if err != nil {
		if errors.Is(err, dsl.ErrAgentSize) {
			return result, errAgentPackageSize
		}
		return result, errInvalidAgentPackage
	}
	if agentOnly {
		if a == nil {
			return result, errInvalidAgentPackage
		}
		return s.importAgentPackage(ctx, sc, a, in.ImportOptions)
	}
	if a != nil {
		if err = s.requireImport(ctx, sc, "agent"); err != nil {
			return result, err
		}
		return s.importAgentPackage(ctx, sc, a, domain.ImportOptions{Target: in.Target, ListMode: in.ListMode})
	}
	if in.PackageSize > dsl.MaxSize+1<<20 {
		return result.Failed(dsl.ErrSize.Error()), nil
	}
	data, err := io.ReadAll(io.NewSectionReader(in.Package, 0, in.PackageSize))
	if err != nil {
		return result, errAgentPackageWrite
	}
	payload, err := dsl.Unpack(data)
	if err != nil {
		return result.Failed(err.Error()), nil
	}
	return s.importYAML(ctx, sc, in.ImportOptions, string(payload), result)
}

// Resolve only the version advertised by the configured template catalog.
// A caller cannot nominate an arbitrary workspace or substitute its own URL.
func (s *Service) agentPackageURL(ctx context.Context, scope domain.Scope, in Source) (string, error) {
	if in.Target != "" || in.YAML != "" || in.URL != "" {
		return "", errInvalidAgentPackage
	}
	template := in.Mode == "template"
	var requested uuid.UUID
	if template {
		var err error
		requested, err = uuid.Parse(in.VersionID)
		if in.PackageURL != "" || uuid.Validate(in.TemplateID) != nil || err != nil {
			return "", errInvalidAgentPackage
		}
	} else if in.PackageURL == "" {
		return "", errInvalidAgentPackage
	}
	if err := s.requireImport(ctx, scope, "agent"); err != nil {
		return "", err
	}
	if in.ListMode != "" && in.ListMode != "agent" {
		return "", domain.Invalid("App mode does not match this app list.")
	}
	if !template {
		return in.PackageURL, nil
	}
	if s.Templates == nil {
		return "", domain.ErrTemplateMissing
	}
	detail, err := s.Templates.Detail(ctx, in.TemplateID)
	if err != nil {
		return "", err
	}
	version, _ := detail["version_id"].(string)
	url, _ := detail["package_url"].(string)
	actual, err := uuid.Parse(version)
	if err != nil || actual != requested || detail["mode"] != "agent" || url == "" {
		return "", domain.ErrTemplateMissing
	}
	return url, nil
}
