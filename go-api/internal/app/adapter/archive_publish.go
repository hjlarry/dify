package adapter

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

type archiveDetails struct {
	TenantPrefix string   `json:"tenant_prefix"`
	Count        int64    `json:"workflow_run_count"`
	Nodes        int64    `json:"workflow_node_execution_count"`
	First        string   `json:"min_created_at"`
	Last         string   `json:"max_created_at"`
	Min          string   `json:"min_run_id"`
	Max          string   `json:"max_run_id"`
	At           string   `json:"archived_at"`
	Campaign     string   `json:"campaign_id"`
	Start        *string  `json:"archive_window_start"`
	End          string   `json:"archive_window_end"`
	RunShard     string   `json:"run_shard"`
	IDs          []string `json:"run_ids"`
}

func (m archiveManifest) stored() (archive.Stored, error) {
	var bad archive.Stored
	at, err := time.Parse(time.RFC3339Nano, m.At)
	if err != nil || len(m.IDs) == 0 || m.Count != int64(len(m.IDs)) || len(m.Tables) != len(archive.TableNames()) ||
		m.Count != m.Tables["workflow_runs"].Rows || m.Nodes != m.Tables["workflow_node_executions"].Rows ||
		m.Min != slices.Min(m.IDs) || m.Max != slices.Max(m.IDs) || m.RunShard != m.Shard || m.Tenant == "" || m.TenantPrefix != m.Tenant[:1] ||
		archive.BundleID(m.IDs) != m.Bundle {
		return bad, errArchiveData
	}
	w, err := m.window()
	if err != nil {
		return bad, err
	}
	seen := map[string]bool{}
	for _, id := range m.IDs {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.String() != id || int(parsed[15]&15)%w.Shards != w.Shard || seen[id] {
			return bad, errArchiveData
		}
		seen[id] = true
	}
	b := archive.Bundle{Period: m.Period, Ref: m.Ref, Runs: m.Count, Bytes: m.Size, ArchivedAt: at.UTC()}
	for _, name := range archive.TableNames() {
		e, ok := m.Tables[name]
		if !ok || e.Size < 1 || e.Rows < 0 || b.Rows > math.MaxInt64-e.Rows || b.Bytes > math.MaxInt64-e.Size {
			return bad, errArchiveData
		}
		b.Rows += e.Rows
		b.Bytes += e.Size
	}
	return archive.Stored{Bundle: b, Tenant: m.Tenant, IDs: m.IDs, Window: w}, nil
}

func (m archiveManifest) window() (archive.Window, error) {
	var w archive.Window
	var err error
	if m.Start != nil {
		w.Start, err = time.Parse(time.RFC3339Nano, *m.Start)
		if err != nil {
			return w, errArchiveData
		}
	}
	w.End, err = time.Parse(time.RFC3339Nano, m.End)
	if err != nil {
		return w, errArchiveData
	}
	if _, err = fmt.Sscanf(m.Shard, "%d-of-%d", &w.Shard, &w.Shards); err != nil || !w.Valid() || w.ShardName() != m.Shard || w.Campaign() != m.Campaign {
		return w, errArchiveData
	}
	return w, nil
}

// Validate both the data and its exact time-ordered membership. The
// caller has already checked the object prefix and workspace.
func checkArchiveRows(w archive.Window, m archive.WorkspaceMonth, ref archive.Ref, ids []string, data archive.Snapshot) ([]archive.Run, error) {
	if err := data.Validate(m, ids); err != nil {
		return nil, err
	}
	runs := make([]archive.Run, 0, len(ids))
	for _, row := range data["workflow_runs"] {
		runs = append(runs, archive.Run{Tenant: m.Tenant, ID: row.String("id"), Created: row["created_at"].(time.Time)})
	}
	batches, err := w.Batches(runs)
	if err != nil || len(batches) != 1 || batches[0].Ref != ref || !slices.Equal(batches[0].IDs(), ids) {
		return nil, errArchiveData
	}
	return batches[0].Runs, nil
}

func (a ArchiveFiles) ReadHistory(ctx context.Context, m archive.WorkspaceMonth, b archive.Bundle) (archive.Stored, archive.Snapshot, error) {
	var bad archive.Stored
	manifest, err := a.manifest(ctx, m, b)
	if err != nil {
		return bad, nil, err
	}
	stored, err := manifest.stored()
	if err != nil {
		return bad, nil, err
	}
	data := archive.Snapshot{}
	for _, name := range archive.TableNames() {
		entry := manifest.Tables[name]
		err = a.inspectEntry(ctx, entry, func(src io.ReaderAt, n int64) error {
			records, err := decodeArchiveTable(ctx, src, n, name, entry.Rows)
			if err == nil {
				data[name] = records
			}
			return err
		})
		if err != nil {
			return bad, nil, err
		}
	}
	runs, err := checkArchiveRows(stored.Window, m, b.Ref, stored.IDs, data)
	if err != nil {
		return bad, nil, err
	}
	if archive.ISO(runs[0].Created) != manifest.First || archive.ISO(runs[len(runs)-1].Created) != manifest.Last {
		return bad, nil, errArchiveData
	}
	return stored, data, nil
}

func (a ArchiveFiles) publishTable(ctx context.Context, prefix, name string, rows []archive.Record, dry bool) (archiveEntry, error) {
	var bad archiveEntry
	f, err := os.CreateTemp("", "archive-history-*.parquet")
	if err != nil {
		return bad, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	digest := md5.New()
	if err = encodeArchiveTable(ctx, io.MultiWriter(f, digest), name, rows); err != nil {
		return bad, err
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return bad, err
	}
	entry := archiveEntry{Key: prefix + "/" + name + ".parquet", Rows: int64(len(rows)), Size: size, Checksum: hex.EncodeToString(digest.Sum(nil))}
	if dry {
		return entry, nil
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return bad, err
	}
	err = a.Bundles.CreateFrom(ctx, entry.Key, f)
	if errors.Is(err, fs.ErrExist) {
		// A crashed attempt may have uploaded this object. Reuse it only
		// after checking every byte against the newly encoded snapshot.
		err = a.inspectEntry(ctx, entry, func(io.ReaderAt, int64) error { return nil })
	}
	return entry, err
}

// PublishHistory uses create-only writes. A failed table upload cannot
// expose a partial manifest or overwrite an already archived run.
func (a ArchiveFiles) PublishHistory(ctx context.Context, w archive.Window, b archive.Batch, data archive.Snapshot, dry bool) (archive.Stored, error) {
	var bad archive.Stored
	ids := b.IDs()
	runs, err := checkArchiveRows(w, b.WorkspaceMonth, b.Ref, ids, data)
	if err != nil {
		return bad, err
	}
	ref := archive.Bundle{Period: b.Period, Ref: b.Ref}
	prefix, err := bundlePrefix(b.WorkspaceMonth, ref)
	if err != nil {
		return bad, err
	}
	existing := func() (archive.Stored, error) {
		current, prior, err := a.ReadHistory(ctx, b.WorkspaceMonth, ref)
		if err != nil {
			return bad, err
		}
		if err = prior.CheckLive(data, true); err != nil {
			return bad, err
		}
		return current, nil
	}
	if !dry {
		if _, err = a.Bundles.Size(ctx, prefix+"/manifest.json"); err == nil {
			return existing()
		} else if !errors.Is(err, fs.ErrNotExist) {
			return bad, err
		}
	}
	manifest := archiveManifest{Period: b.Period, Ref: b.Ref, Tenant: b.Tenant, Prefix: prefix, Version: "2.0", Format: "parquet", Tables: map[string]archiveEntry{},
		archiveDetails: archiveDetails{TenantPrefix: b.Tenant[:1], Count: int64(len(ids)), Nodes: int64(len(data["workflow_node_executions"])), RunShard: b.Shard, IDs: ids,
			First: archive.ISO(runs[0].Created), Last: archive.ISO(runs[len(runs)-1].Created), Min: slices.Min(ids), Max: slices.Max(ids),
			At: archive.ISO(time.Now().UTC().Truncate(time.Microsecond)) + "+00:00", Campaign: w.Campaign(), End: archive.ISO(w.End) + "Z"}}
	if !w.Start.IsZero() {
		start := archive.ISO(w.Start) + "Z"
		manifest.Start = &start
	}
	for _, name := range archive.TableNames() {
		entry, err := a.publishTable(ctx, prefix, name, data[name], dry)
		if err != nil {
			return bad, err
		}
		manifest.Tables[name] = entry
	}
	raw, err := json.Marshal(manifest)
	if err != nil || len(raw) > 64<<20 {
		return bad, errArchiveData
	}
	manifest.Size = int64(len(raw))
	stored, err := manifest.stored()
	if dry || err != nil {
		return stored, err
	}
	err = a.Bundles.Create(ctx, prefix+"/manifest.json", raw)
	if errors.Is(err, fs.ErrExist) {
		return existing()
	}
	if err != nil {
		return bad, err
	}
	return stored, nil
}
