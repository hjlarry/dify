package usecase

import (
	"context"
	"slices"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Service) DiscoverToolPackages(ctx context.Context, tenant, query string) ([]domain.ToolPackage, error) {
	if !s.Auth.Config.Marketplace {
		return nil, domain.ErrInvalid
	}
	page, err := s.Packages.Search(ctx, query, "tool", 1, 5)
	if err != nil {
		return nil, domain.ErrMarketplace
	}
	if len(page.Plugins) == 0 {
		return []domain.ToolPackage{}, nil
	}
	installed, err := s.Daemon.Installed(ctx, tenant, "tool")
	if err != nil {
		return nil, domain.ErrMarketplace
	}
	hits := []domain.MarketplacePlugin{}
	for _, hit := range page.Plugins[:min(5, len(page.Plugins))] {
		if hit.Category == "tool" && !slices.Contains(installed, hit.PluginID) {
			hits = append(hits, hit)
		}
	}
	if len(hits) == 0 {
		return []domain.ToolPackage{}, nil
	}
	result, err := s.Packages.ToolPackages(ctx, hits)
	if err != nil {
		return nil, domain.ErrProtocol
	}
	return result, nil
}
