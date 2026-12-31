package adapter

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

type ArchiveFiles struct {
	Bundles, Exports blob.Store
}

var (
	errArchiveScope   = errors.New("invalid workflow archive identity")
	errArchiveData    = errors.New("workflow archive integrity check failed")
	errArchiveStorage = errors.New("workflow archive storage unavailable")
	archiveShard      = regexp.MustCompile(`^[0-9]{2}-of-[0-9]{2}$`)
	archiveBundleID   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	archiveTableName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	archiveTag        = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

type archiveEntry struct {
	Key      string `json:"object_key"`
	Size     int64  `json:"size_bytes"`
	Checksum string `json:"checksum"`
	Rows     int64  `json:"row_count"`
}
type archiveManifest struct {
	archiveDetails
	Size int64 `json:"-"`
	archive.Period
	archive.Ref
	Tenant  string                  `json:"tenant_id"`
	Version string                  `json:"schema_version"`
	Format  string                  `json:"archive_format"`
	Prefix  string                  `json:"object_prefix"`
	Tables  map[string]archiveEntry `json:"tables"`
}

func archiveMonthPath(m archive.WorkspaceMonth) string {
	return fmt.Sprintf("workflow-runs/v2/tenant_prefix=%s/tenant_id=%s/year=%04d/month=%02d", m.Tenant[:1], m.Tenant, m.Year, m.Month)
}

func bundlePrefix(m archive.WorkspaceMonth, b archive.Bundle) (string, error) {
	if uuid.Validate(m.Tenant) != nil || !m.Valid() || b.Period != m.Period || !archiveShard.MatchString(b.Shard) || !archiveBundleID.MatchString(b.Bundle) {
		return "", errArchiveScope
	}
	return archiveMonthPath(m) + "/shard=" + b.Shard + "/bundle=" + b.Bundle, nil
}

func (a ArchiveFiles) manifest(ctx context.Context, m archive.WorkspaceMonth, b archive.Bundle) (archiveManifest, error) {
	var manifest archiveManifest
	prefix, err := bundlePrefix(m, b)
	if err != nil {
		return manifest, err
	}
	raw, err := a.Bundles.Read(ctx, prefix+"/manifest.json", 64<<20)
	if err != nil {
		return manifest, err
	}
	if json.Unmarshal(raw, &manifest) != nil || manifest.Tenant != m.Tenant || manifest.Period != m.Period || manifest.Ref != b.Ref || manifest.Prefix != prefix ||
		manifest.Version != "2.0" || manifest.Format != "parquet" || len(manifest.Tables) == 0 {
		return manifest, errArchiveScope
	}
	for name, entry := range manifest.Tables {
		if !archiveTableName.MatchString(name) || entry.Key != prefix+"/"+name+".parquet" || entry.Size < 0 || entry.Size == math.MaxInt64 || !archiveTag.MatchString(entry.Checksum) {
			return manifest, errArchiveData
		}
	}
	manifest.Size = int64(len(raw))
	return manifest, nil
}

// The V2 manifest contains the original MD5 object checksum. Verify the
// complete file before the Parquet reader sees a byte.
func (a ArchiveFiles) inspectEntry(ctx context.Context, entry archiveEntry, visit func(io.ReaderAt, int64) error) error {
	src, size, err := a.Bundles.Stream(ctx, entry.Key)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if size >= 0 && size != entry.Size {
		return errArchiveData
	}
	f, err := os.CreateTemp("", "workflow-archive-*.parquet")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	hash := md5.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(src, entry.Size+1))
	if err != nil {
		return err
	}
	if n != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.Checksum {
		return errArchiveData
	}
	return visit(f, n)
}

func (a ArchiveFiles) writeEntry(ctx context.Context, entry archiveEntry, open func() (io.Writer, error), header bool) (bool, error) {
	var wrote bool
	err := a.inspectEntry(ctx, entry, func(f io.ReaderAt, n int64) error {
		var err error
		wrote, err = writeArchiveTable(ctx, f, n, open, header)
		return err
	})
	return wrote, err
}

func (a ArchiveFiles) pack(ctx context.Context, z *zip.Writer, t archive.Task, rows []archive.Bundle, check func() error) error {
	tables := map[string][]archiveEntry{}
	m := archive.WorkspaceMonth{Tenant: t.Tenant, Period: t.Period}
	for _, row := range rows {
		if err := check(); err != nil {
			return err
		}
		manifest, err := a.manifest(ctx, m, row)
		if err != nil {
			return err
		}
		for name, entry := range manifest.Tables {
			tables[name] = append(tables[name], entry)
		}
	}
	root := "workflow-run-logs-" + t.String() + "/"
	for _, name := range slices.Sorted(maps.Keys(tables)) {
		var dest io.Writer
		open := func() (io.Writer, error) {
			if dest != nil {
				return dest, nil
			}
			var err error
			dest, err = z.Create(root + name + ".csv")
			return dest, err
		}
		wrote := false
		for _, entry := range tables[name] {
			if err := check(); err != nil {
				return err
			}
			emitted, err := a.writeEntry(ctx, entry, open, !wrote)
			if err != nil {
				return err
			}
			wrote = wrote || emitted
		}
	}
	return nil
}

func (a ArchiveFiles) Prepare(ctx context.Context, t archive.Task, rows []archive.Bundle, check func() error) (int64, error) {
	if a.Bundles == nil || a.Exports == nil {
		return 0, errArchiveStorage
	}
	selected, ok := t.Select(rows)
	if !ok || !archiveTag.MatchString(t.Execution) {
		return 0, errArchiveScope
	}
	f, err := os.CreateTemp("", "workflow-archive-*.zip")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	defer func() { _ = f.Close() }()
	z := zip.NewWriter(f)
	if err := a.pack(ctx, z, t, selected, check); err != nil {
		return 0, err
	}
	if err := z.Close(); err != nil {
		return 0, err
	}
	size, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if err = check(); err != nil {
		return 0, err
	}
	return size, a.Exports.CreateFrom(ctx, t.ObjectKey(), f)
}

func (a ArchiveFiles) Discard(ctx context.Context, t archive.Task) error {
	if a.Exports == nil || uuid.Validate(t.Tenant) != nil || !t.Period.Valid() || !archiveTag.MatchString(t.ID) || !archiveTag.MatchString(t.Execution) {
		return errArchiveScope
	}
	return a.Exports.Remove(ctx, t.ObjectKey())
}

func (a ArchiveFiles) Sign(ctx context.Context, t archive.Task, ttl time.Duration) (string, error) {
	s, ok := a.Exports.(blob.SignedStore)
	if !ok {
		return "", errArchiveStorage
	}
	expected := t.DownloadPrefix(t.Tenant) + t.ID
	if uuid.Validate(t.Tenant) != nil || !t.Period.Valid() || !archiveTag.MatchString(t.ID) || !fs.ValidPath(t.Key) ||
		t.Key != expected+".zip" && (!strings.HasPrefix(t.Key, expected+"/") || !strings.HasSuffix(t.Key, ".zip")) ||
		t.Filename == nil || strings.ContainsAny(*t.Filename, "/\\\r\n") {
		return "", errArchiveScope
	}
	return s.DownloadURL(ctx, t.Key, *t.Filename, "application/zip", ttl)
}
