package usecase

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func dependencyField(source string) string {
	switch source {
	case "marketplace":
		return "marketplace_plugin_unique_identifier"
	case "github":
		return "github_plugin_unique_identifier"
	case "package":
		return "plugin_unique_identifier"
	default:
		return ""
	}
}

func declaration(ids []string, source, identifier string, meta domain.Object) (domain.Object, error) {
	id, _, ok := strings.Cut(identifier, ":")
	if !ok || !slices.Contains(ids, id) {
		return nil, domain.ErrProtocol
	}
	field := dependencyField(source)
	if field == "" {
		return nil, identity.Reject(400, "invalid_param", "Remove remote debugging plugins before exporting this app.")
	}
	value := domain.Object{field: identifier, "version": nil}
	if source == "github" {
		for _, k := range []string{"repo", "version", "package"} {
			if s, ok := meta[k].(string); ok && s != "" {
				value[k] = s
			} else {
				return nil, domain.ErrProtocol
			}
		}
	}
	return domain.Object{"type": source, "value": value, "current_identifier": nil}, nil
}

func (s *Service) InstalledPlugins(ctx context.Context, tenant string, ids []string) ([]domain.Object, error) {
	out := make([]domain.Object, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Daemon.ByPluginIDs(ctx, tenant, ids)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		identifier, _ := row["plugin_unique_identifier"].(string)
		source, _ := row["source"].(string)
		meta, _ := row["meta"].(domain.Object)
		decl, err := declaration(ids, source, identifier, meta)
		if err != nil {
			return nil, err
		}
		out = append(out, decl)
	}
	return out, nil
}

func (s *Service) LatestPlugins(ctx context.Context, ids []string) ([]domain.Object, error) {
	out := make([]domain.Object, 0, len(ids))
	if len(ids) == 0 || !s.Auth.Config.Marketplace {
		return out, nil
	}
	latest, err := s.Packages.Latest(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, plugin := range latest {
		decl, err := declaration(ids, "marketplace", plugin.Identifier, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, decl)
	}
	return out, nil
}

var packageVersion = regexp.MustCompile(`:([0-9]+[.][0-9]+[.][0-9]+([+-][0-9A-Za-z.-]+)?)(@|$)`)

func (s *Service) MissingPlugins(ctx context.Context, tenant string, deps []domain.Object) ([]domain.Object, error) {
	out := []domain.Object{}
	if len(deps) == 0 {
		return out, nil
	}
	ids := make([]string, len(deps))
	for i, d := range deps {
		source, _ := d["type"].(string)
		v, _ := d["value"].(domain.Object)
		field := dependencyField(source)
		key, _ := v[field].(string)
		if field == "" || key == "" {
			return nil, domain.ErrInvalid
		}
		ids[i] = key
	}
	rows, err := s.Daemon.Missing(ctx, tenant, ids)
	if err != nil {
		return nil, err
	}
	missing := map[string]any{}
	for _, row := range rows {
		key, _ := row["plugin_unique_identifier"].(string)
		if key == "" {
			return nil, domain.ErrProtocol
		}
		missing[key] = row["current_identifier"]
	}
	for i, id := range ids {
		current, absent := missing[id]
		if !absent {
			continue
		}
		dep := deps[i]
		v := maps.Clone(dep["value"].(domain.Object))
		if dep["type"] == "marketplace" {
			if match := packageVersion.FindStringSubmatch(id); match != nil {
				v["version"] = match[1]
			}
		}
		out = append(out, domain.Object{"type": dep["type"], "value": v, "current_identifier": current})
	}
	return out, nil
}
