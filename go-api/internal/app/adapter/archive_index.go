package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

type shardIndex struct {
	Version   string   `json:"schema_version"`
	Format    string   `json:"archive_format"`
	Prefix    string   `json:"object_prefix"`
	Updated   string   `json:"updated_at"`
	Keys      []string `json:"manifest_keys"`
	IDs       []string `json:"run_ids"`
	Campaigns []string `json:"campaign_ids"`
}

func (a ArchiveFiles) readShardIndex(ctx context.Context, prefix string) (shardIndex, error) {
	var s shardIndex
	raw, err := a.Bundles.Read(ctx, prefix+"/index.json", 64<<20)
	if err != nil {
		return s, err
	}
	if json.Unmarshal(raw, &s) != nil || s.Prefix != prefix || s.Format != "parquet" || s.Version != "2.0" || s.Keys == nil || s.IDs == nil {
		return s, errArchiveScope
	}
	for _, values := range [][]string{s.Keys, s.IDs, s.Campaigns} {
		slices.Sort(values)
		if len(slices.Compact(values)) != len(values) {
			return s, errArchiveData
		}
	}
	for _, key := range s.Keys {
		id := strings.TrimSuffix(strings.TrimPrefix(key, prefix+"/bundle="), "/manifest.json")
		if !archiveBundleID.MatchString(id) || key != prefix+"/bundle="+id+"/manifest.json" {
			return s, errArchiveScope
		}
	}
	for _, id := range s.IDs {
		if v, err := uuid.Parse(id); err != nil || v.String() != id {
			return s, errArchiveScope
		}
	}
	return s, nil
}

// Scan all shards, including older shard counts. The manifest is the
// publication boundary. A shard index can lag a committed manifest or
// outlive a user's permanent archive deletion.
func (a ArchiveFiles) Inventory(ctx context.Context, m archive.WorkspaceMonth) (archive.Inventory, error) {
	result := archive.Inventory{Seen: map[string]bool{}}
	if !m.Valid() || uuid.Validate(m.Tenant) != nil {
		return result, errArchiveScope
	}
	dir := archiveMonthPath(m)
	keys, err := a.Bundles.ListTree(ctx, dir)
	if err != nil {
		return result, err
	}
	slices.Sort(keys)
	live := map[string]bool{}
	for _, key := range keys {
		rest, ok := strings.CutPrefix(key, dir+"/shard=")
		shard, name, found := strings.Cut(rest, "/")
		if !ok || !found || !archiveShard.MatchString(shard) {
			return result, errArchiveScope
		}
		if name == "index.json" {
			prior, err := a.readShardIndex(ctx, strings.TrimSuffix(key, "/index.json"))
			if err != nil {
				return result, err
			}
			for _, id := range prior.IDs {
				result.Seen[id] = true
			}
			continue
		}
		if !strings.HasSuffix(name, "/manifest.json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "bundle="), "/manifest.json")
		if name != "bundle="+id+"/manifest.json" {
			return result, errArchiveScope
		}
		b := archive.Bundle{Period: m.Period, Ref: archive.Ref{Shard: shard, Bundle: id}}
		manifest, err := a.manifest(ctx, m, b)
		if err != nil {
			return result, err
		}
		stored, err := manifest.stored()
		if err != nil {
			return result, err
		}
		for _, id := range stored.IDs {
			if live[id] {
				return result, errArchiveData
			}
			live[id], result.Seen[id] = true, true
		}
		result.Entries = append(result.Entries, stored)
	}
	return result, nil
}

// RefreshIndexes runs under the same month lease as publication and file
// deletion. Merge the prior membership even when its old files are gone.
func (a ArchiveFiles) RefreshIndexes(ctx context.Context, m archive.WorkspaceMonth, entries []archive.Stored) error {
	shards := map[string][]archive.Stored{}
	for _, row := range entries {
		if _, err := bundlePrefix(m, row.Bundle); err != nil {
			return err
		}
		if row.Tenant != m.Tenant || !row.Window.Valid() || row.Shard != row.Window.ShardName() {
			return errArchiveScope
		}
		if len(row.IDs) == 0 || archive.BundleID(row.IDs) != row.Ref.Bundle {
			return errArchiveData
		}
		shards[row.Shard] = append(shards[row.Shard], row)
	}
	for shard, rows := range shards {
		prefix := archiveMonthPath(m) + "/shard=" + shard
		idx, err := a.readShardIndex(ctx, prefix)
		if errors.Is(err, fs.ErrNotExist) {
			idx = shardIndex{Version: "2.0", Format: "parquet", Prefix: prefix}
		} else if err != nil {
			return err
		}
		before := len(idx.Keys) + len(idx.IDs) + len(idx.Campaigns)
		for _, row := range rows {
			idx.Keys = append(idx.Keys, prefix+"/bundle="+row.Ref.Bundle+"/manifest.json")
			idx.IDs = append(idx.IDs, row.IDs...)
			idx.Campaigns = append(idx.Campaigns, row.Window.Campaign())
		}
		for _, values := range []*[]string{&idx.Keys, &idx.IDs, &idx.Campaigns} {
			slices.Sort(*values)
			*values = slices.Compact(*values)
		}
		if before == len(idx.Keys)+len(idx.IDs)+len(idx.Campaigns) {
			continue
		}
		idx.Updated = archive.ISO(time.Now().UTC()) + "+00:00"
		raw, err := json.Marshal(idx)
		if err != nil || len(raw) > 64<<20 {
			return errArchiveData
		}
		if err = a.Bundles.Replace(ctx, prefix+"/index.json", raw); err != nil {
			return err
		}
	}
	return nil
}
