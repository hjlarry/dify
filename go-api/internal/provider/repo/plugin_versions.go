package repo

import (
	"context"
	"encoding/json"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (s *Store) pluginVersionKey(id string) string {
	return s.key("plugin_service:latest_plugin:" + id)
}

// Version lookups are advisory. A corrupt or expired entry is a cache miss.
func (s *Store) CachedPluginVersions(ctx context.Context, ids []string) map[string]*domain.PluginVersion {
	versions := make(map[string]*domain.PluginVersion, len(ids))
	if s.Cache == nil || len(ids) == 0 {
		return versions
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = s.pluginVersionKey(id)
	}
	rows, err := s.Cache.MGet(ctx, keys...).Result()
	if err != nil {
		return versions
	}
	for i, row := range rows {
		raw, ok := row.(string)
		if !ok {
			continue
		}
		var version domain.PluginVersion
		if json.Unmarshal([]byte(raw), &version) == nil && version.PluginID == ids[i] && version.Valid() {
			versions[version.PluginID] = &version
		}
	}
	return versions
}

func (s *Store) CachePluginVersions(ctx context.Context, versions []domain.PluginVersion) {
	if s.Cache == nil || len(versions) == 0 {
		return
	}
	pipe := s.Cache.Pipeline()
	for _, v := range versions {
		raw, err := json.Marshal(v)
		if err == nil && v.Valid() {
			pipe.Set(ctx, s.pluginVersionKey(v.PluginID), raw, 5*time.Minute)
		}
	}
	_, _ = pipe.Exec(ctx)
}

// Keep both the legacy unversioned key and readers using a generation counter
// coherent while a workspace still has rolling workers on the previous binary.
func (s *Store) InvalidatePluginCatalog(ctx context.Context, tenant string) {
	if s.Cache == nil {
		return
	}
	pipe := s.Cache.Pipeline()
	pipe.Del(ctx, s.key("plugin_model_providers:tenant_id:"+tenant))
	pipe.Incr(ctx, s.key("plugin_model_providers_generation:tenant_id:"+tenant))
	_, _ = pipe.Exec(ctx)
}

func (s *Store) upgradeSnapshotKey(id string) string {
	return s.key("plugin_autoupgrade_check_task:cached_plugin_snapshot:" + id)
}

// A missing key is a cache miss. JSON null is a confirmed missing plugin.
func (s *Store) CachedUpgradeSnapshots(ctx context.Context, ids []string) map[string]*domain.UpgradeSnapshot {
	found := make(map[string]*domain.UpgradeSnapshot, len(ids))
	if s.Cache == nil || len(ids) == 0 {
		return found
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = s.upgradeSnapshotKey(id)
	}
	rows, err := s.Cache.MGet(ctx, keys...).Result()
	if err != nil {
		return found
	}
	for i, row := range rows {
		raw, ok := row.(string)
		if !ok {
			continue
		}
		var snapshot *domain.UpgradeSnapshot
		if json.Unmarshal([]byte(raw), &snapshot) == nil && (snapshot == nil || snapshot.PluginID == ids[i] && snapshot.Valid()) {
			found[ids[i]] = snapshot
		}
	}
	return found
}

func (s *Store) CacheUpgradeSnapshots(ctx context.Context, values map[string]*domain.UpgradeSnapshot) error {
	if len(values) == 0 {
		return nil
	}
	if s.Cache == nil {
		return domain.ErrProtocol
	}
	pipe := s.Cache.Pipeline()
	for id, v := range values {
		if !domain.ValidPluginID(id) || v != nil && (v.PluginID != id || !v.Valid()) {
			return domain.ErrProtocol
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		pipe.Set(ctx, s.upgradeSnapshotKey(id), raw, time.Hour)
	}
	_, err := pipe.Exec(ctx)
	return err
}
