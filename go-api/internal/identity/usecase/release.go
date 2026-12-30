package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) CheckVersion(ctx context.Context, current string) domain.Release {
	if c.LookupRelease != nil {
		release, err := c.LookupRelease(ctx, current)
		if err != nil {
			return domain.Release{Version: current}
		}
		if domain.IsUpgrade(release.Version, current) {
			return release
		}
	}
	return domain.Release{Version: domain.InstalledVersion}
}
