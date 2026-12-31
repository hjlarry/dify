package adapter

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func sampleBundles(t *testing.T) (ArchiveFiles, archive.Task, []archive.Bundle) {
	t.Helper()
	a := ArchiveFiles{Bundles: blob.Local{Root: t.TempDir()}, Exports: blob.Local{Root: t.TempDir()}}
	m := archive.WorkspaceMonth{Tenant: uuid.NewString(), Period: archive.Period{Year: 2025, Month: 3}}
	var rows []archive.Bundle
	for _, shard := range []string{"00-of-02", "01-of-02"} {
		row := archive.Bundle{Period: m.Period, Ref: archive.Ref{Shard: shard, Bundle: "one"}}
		rows = append(rows, row)
		prefix, err := bundlePrefix(m, row)
		if err != nil {
			t.Fatal(err)
		}
		manifest := archiveManifest{Period: m.Period, Ref: row.Ref, Version: "2.0", Format: "parquet", Tenant: m.Tenant, Prefix: prefix, Tables: map[string]archiveEntry{}}
		for name, sample := range map[string]string{"workflow_runs": "logs", "workflow_pauses": "empty", "workflow_app_logs": "header"} {
			data, err := os.ReadFile("testdata/archive/" + sample + ".parquet")
			if err != nil {
				t.Fatal(err)
			}
			entry := archiveEntry{Key: prefix + "/" + name + ".parquet", Size: int64(len(data)), Checksum: fmt.Sprintf("%x", md5.Sum(data))}
			manifest.Tables[name] = entry
			if err := a.Bundles.Create(t.Context(), entry.Key, data); err != nil {
				t.Fatal(err)
			}
		}
		b, _ := json.Marshal(manifest)
		if err := a.Bundles.Create(t.Context(), prefix+"/manifest.json", b); err != nil {
			t.Fatal(err)
		}
	}
	task, _ := archive.Group(rows)[0].Queue(m.Tenant, "actor", archive.Task{}, time.Now())
	return a, task.Claim(time.Now()), rows
}

func TestArchiveZIP(t *testing.T) {
	a, task, rows := sampleBundles(t)
	ctx := t.Context()
	check := func() error { return nil }
	n, err := a.Prepare(ctx, task, rows, check)
	if err != nil {
		t.Fatal(err)
	}
	data, err := a.Exports.Read(ctx, task.ObjectKey(), n)
	if err != nil || int64(len(data)) != n {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), n)
	if err != nil || len(z.File) != 2 {
		t.Fatal("missing CSV", err)
	}
	for idx, file := range z.File {
		f, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if idx == 0 {
			if file.Name != "workflow-run-logs-2025-03/workflow_app_logs.csv" || string(raw) != `"name","number"
` {
				t.Fatal(file.Name, string(raw))
			}
		} else if file.Name != "workflow-run-logs-2025-03/workflow_runs.csv" || bytes.Count(raw, []byte("title")) != 1 || bytes.Count(raw, []byte("'=danger")) != 2 {
			t.Fatal(file.Name, string(raw))
		}
	}
	if err = a.Discard(ctx, task); err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("stopped")
	if _, err = a.Prepare(ctx, task, rows, func() error { return stopped }); !errors.Is(err, stopped) {
		t.Fatal(err)
	}
	m := archive.WorkspaceMonth{Tenant: task.Tenant, Period: task.Period}
	manifest, err := a.manifest(ctx, m, rows[0])
	if err != nil {
		t.Fatal(err)
	}
	write := func() {
		raw, _ := json.Marshal(manifest)
		if err := a.Bundles.Replace(ctx, manifest.Prefix+"/manifest.json", raw); err != nil {
			t.Fatal(err)
		}
	}
	reject := func() {
		t.Helper()
		write()
		if _, err := a.Prepare(ctx, task, rows, check); err == nil {
			t.Fatal("mismatched files accepted")
		}
		if _, err := a.Exports.Read(ctx, task.ObjectKey(), 1); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("partial file", err)
		}
	}
	manifest.Tenant = uuid.NewString()
	reject()
	manifest.Tenant = task.Tenant
	old := manifest.Tables["workflow_runs"]
	bad := old
	bad.Size++
	manifest.Tables["workflow_runs"] = bad
	reject()
	bad = old
	bad.Checksum = strings.Repeat("a", 32)
	manifest.Tables["workflow_runs"] = bad
	reject()
	bad = old
	bad.Key = "other/workflow_runs.parquet"
	manifest.Tables["workflow_runs"] = bad
	reject()
	bad.Key = manifest.Prefix + "/../escape.parquet"
	manifest.Tables["../escape"] = bad
	manifest.Tables["workflow_runs"] = old
	reject()
}

type archiveSigner struct{ blob.Local }

func (archiveSigner) DownloadURL(_ context.Context, key, name, mime string, ttl time.Duration) (string, error) {
	if mime != "application/zip" || ttl != time.Minute {
		return "", errArchiveScope
	}
	return key, nil
}

func TestArchiveStorageScope(t *testing.T) {
	a, task, _ := sampleBundles(t)
	a.Exports = archiveSigner{}
	task = task.Complete(800, time.Now())
	if key, err := a.Sign(t.Context(), task, time.Minute); err != nil || key != task.Key {
		t.Fatal(key, err)
	}
	for _, key := range []string{"public.zip", strings.Replace(task.Key, task.Tenant, uuid.NewString(), 1), task.Key + "/../other.zip"} {
		task.Key = key
		if _, err := a.Sign(t.Context(), task, time.Minute); err == nil {
			t.Fatal(key)
		}
	}
}
