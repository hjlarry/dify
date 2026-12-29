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
