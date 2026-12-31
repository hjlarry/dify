package adapter

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

// Only a single historical execution can be in a V1 ZIP. Bound both
// the downloaded and inflated sizes before parsing untrusted members.
const legacyHistoryLimit = 512 << 20

type legacyEntry struct {
	Size     *int64 `json:"size_bytes"`
	Rows     *int64 `json:"row_count"`
	Checksum string `json:"checksum"`
}

type legacyManifest struct {
	Version string                 `json:"schema_version"`
	Tenant  string                 `json:"tenant_id"`
	App     string                 `json:"app_id"`
	Run     string                 `json:"workflow_run_id"`
	Flow    string                 `json:"workflow_id"`
	Tables  map[string]legacyEntry `json:"tables"`
}

func legacyHistoryKey(r archive.LegacyRun) string {
	m := r.Month()
	return fmt.Sprintf("%s/app_id=%s/year=%04d/month=%02d/workflow_run_id=%s/archive.v1.0.zip", r.Tenant, r.App, m.Year, m.Month, r.ID)
}

func readLegacyMember(ctx context.Context, f *zip.File, table string, entry legacyEntry) ([]archive.Record, error) {
	if f == nil || entry.Rows == nil || entry.Size == nil || *entry.Rows < 0 || *entry.Size != int64(f.UncompressedSize64) || !archiveTag.MatchString(entry.Checksum) {
		return nil, errArchiveData
	}
	src, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()
	digest := md5.New()
	lines := bufio.NewReader(io.TeeReader(src, digest))
	var rows []archive.Record
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, err := lines.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			row, e := archive.DecodeLegacyRecord(table, line)
			if e != nil {
				return nil, e
			}
			rows = append(rows, row)
		}
		if err == io.EOF {
			break
		}
	}
	if int64(len(rows)) != *entry.Rows || hex.EncodeToString(digest.Sum(nil)) != entry.Checksum {
		return nil, errArchiveData
	}
	return rows, nil
}

func (a ArchiveFiles) ReadLegacyHistory(ctx context.Context, r archive.LegacyRun) (archive.Snapshot, error) {
	if !r.Valid() {
		return nil, errArchiveScope
	}
	body, err := a.Bundles.Read(ctx, legacyHistoryKey(r), legacyHistoryLimit)
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil || len(z.File) != 1+len(archive.TableNames()) {
		return nil, errArchiveData
	}
	files := map[string]*zip.File{}
	left := uint64(legacyHistoryLimit)
	for _, f := range z.File {
		if files[f.Name] != nil || f.UncompressedSize64 > left || !f.Mode().IsRegular() {
			return nil, errArchiveData
		}
		left -= f.UncompressedSize64
		files[f.Name] = f
	}
	meta := files["manifest.json"]
	if meta == nil || meta.UncompressedSize64 > 1<<20 {
		return nil, errArchiveData
	}
	src, err := meta.Open()
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(src)
	if closeErr := src.Close(); err == nil {
		err = closeErr
	}
	var m legacyManifest
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Version != "1.0" || m.Tenant != r.Tenant || m.App != r.App ||
		m.Run != r.ID || m.Flow != r.Flow || len(m.Tables) != len(archive.TableNames()) {
		return nil, errArchiveData
	}
	data := archive.Snapshot{}
	for _, name := range archive.TableNames() {
		records, err := readLegacyMember(ctx, files[name+".jsonl"], name, m.Tables[name])
		if err != nil {
			return nil, err
		}
		data[name] = records
	}
	if err = r.Check(data); err != nil {
		return nil, err
	}
	return data, nil
}
