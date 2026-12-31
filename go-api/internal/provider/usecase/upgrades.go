package usecase

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

// The anchor remains fixed on producer retries. Marketplace failure ends
// this cycle instead of amplifying an outage through per-tenant requests.
func (s *Service) SchedulePluginUpgrades(ctx context.Context, anchor time.Time) error {
	if !s.Auth.Config.Marketplace {
		return nil
	}
	var err error
	warmed := false
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(30 * time.Second):
			}
		}
		if !warmed {
			var due bool
			due, err = s.Store.HasPluginUpgrades(ctx, anchor)
			if err != nil {
				continue
			}
			if !due {
				return nil
			}
			rows, fetchErr := s.Packages.UpgradeSnapshots(ctx, nil)
			if fetchErr != nil {
				return fetchErr
			}
			updates := make(map[string]*domain.UpgradeSnapshot, len(rows))
			for _, v := range rows {
				updates[v.PluginID] = &v
			}
			if err = s.Store.CacheUpgradeSnapshots(ctx, updates); err != nil {
				return err
			}
			warmed = true
		}
		if _, err = s.Store.SchedulePluginUpgrades(ctx, anchor); err == nil {
			return nil
		}
	}
	return err
}

func (s *Service) upgradeVersions(ctx context.Context, ids []string) (map[string]*domain.UpgradeSnapshot, error) {
	versions := s.Store.CachedUpgradeSnapshots(ctx, ids)
	missing := make([]string, 0, len(ids))
	updates := map[string]*domain.UpgradeSnapshot{}
	for _, id := range ids {
		if _, ok := versions[id]; ok {
			continue
		}
		if _, ok := updates[id]; ok {
			continue
		}
		missing = append(missing, id)
		updates[id] = nil
	}
	if len(missing) == 0 {
		return versions, nil
	}
	rows, err := s.Packages.UpgradeSnapshots(ctx, missing)
	if err != nil {
		return versions, err
	}
	for _, v := range rows {
		updates[v.PluginID] = &v
		versions[v.PluginID] = &v
	}
	// Failure to cache a successful batch must not discard its results.
	_ = s.Store.CacheUpgradeSnapshots(ctx, updates)
	return versions, nil
}

func (s *Service) checkPluginUpgrades(ctx context.Context, j domain.PluginUpgrade) error {
	u := j.Settings
	if !u.Valid() || !domain.ValidCategory(j.Category) {
		return domain.ErrProtocol
	}
	if u.Setting == "disabled" || u.Mode == "partial" && len(u.Include) == 0 {
		return nil
	}
	plugins, err := s.PluginCatalog(ctx, j.Tenant)
	if err != nil {
		return err
	}
	var ids []string
	eligible := plugins[:0]
	for _, p := range plugins {
		if u.Includes(p.Installation, p.Category, j.Category) {
			eligible = append(eligible, p)
			ids = append(ids, p.Plugin)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	versions, err := s.upgradeVersions(ctx, ids)
	for _, p := range eligible {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		v := versions[p.Plugin]
		if v == nil || !u.Changes(p.Version, v.Version) {
			continue
		}
		_, upgradeErr := s.Install(ctx, domain.Scope{Tenant: j.Tenant}, "marketplace", true, Install{Original: p.Identifier, New: v.Identifier})
		err = errors.Join(err, upgradeErr)
	}
	return err
}

// The daemon owns the installation task after acceptance. Like 1.21.1,
// attempted checks finish even on individual plugin failures. Shutdown leaves
// the reservation recoverable, with one minute between timeout and lease expiry.
func (s *Service) ProcessPluginUpgrade(ctx context.Context, j domain.PluginUpgrade) error {
	work, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	err := s.checkPluginUpgrades(work, j)
	if work.Err() != nil {
		return work.Err()
	}
	return errors.Join(err, s.Store.FinishPluginUpgrade(work, j))
}

func (s *Service) RunPluginUpgrades(ctx context.Context, parallel int, logger *slog.Logger) error {
	var running sync.WaitGroup
	defer running.Wait()
	slots := make(chan struct{}, max(1, min(20, parallel)))
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case slots <- struct{}{}:
		}
		j, err := s.Store.ClaimPluginUpgrade(ctx)
		if err != nil || j == nil {
			<-slots
			if err != nil && ctx.Err() == nil {
				logger.WarnContext(ctx, "plugin upgrade admission failed")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		running.Go(func() {
			defer func() { <-slots }()
			if err := s.ProcessPluginUpgrade(ctx, *j); err != nil && ctx.Err() == nil {
				logger.WarnContext(ctx, "plugin upgrade check failed", "tenant_id", j.Tenant, "category", j.Category)
			}
		})
	}
	return ctx.Err()
}
