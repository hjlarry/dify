package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestLogExportOptions(t *testing.T) {
	const id = "81ca336d-5554-4fcb-93fa-a1338845ee55"
	const normal = "--app-id " + id + " --filename year/logs.CSV --end-before 2025-02-01 "
	for _, extra := range []string{
		"--agent-id " + id, "--annotation-status invalid", "--account-id invalid", "--end-user-id=",
		"--start-from 2025-02-01", "--start-from 2025-02-03", "--start-from=", "--end-before=0001-01-01", "--end-before bad",
		"--filename=", "--filename /", "--filename=..", "--use-cloud-storage --filename /abc",
		"--use-cloud-storage --filename a/../b", "--use-cloud-storage --filename a\\b", "trailing",
	} {
		if _, err := parseLogExport(strings.Fields(normal+extra), io.Discard); err == nil {
			t.Fatal(extra)
		}
	}
	o, err := parseLogExport(strings.Fields(normal+"--start-from 2025-01-01T12:00:00 --account-id "+id+" --account-id "+id), io.Discard)
	if err != nil || o.filename != "year/logs.CSV" || len(o.filters.Accounts) != 1 {
		t.Fatal(o, err)
	}
	for _, kind := range []string{"workflow", "conversation", "agent"} {
		task := domain.ExportTask{Kind: kind}
		if err = o.configure(&task); err != nil {
			t.Fatal(err)
		}
		want := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
		if kind != "agent" {
			want = want.Add(-time.Microsecond)
		}
		if !task.Filters.End.Equal(want) {
			t.Fatal(kind, task.Filters.End)
		}
	}
	o.filters.Annotation = "annotated"
	if err = o.configure(&domain.ExportTask{Kind: "workflow"}); err == nil {
		t.Fatal("accepted conversation-only filter")
	}
}

func TestLogExportPublish(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "saved.csv")
	if err := os.WriteFile(file, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	storage := blob.Local{Root: root}
	ctx := t.Context()
	for _, remote := range []bool{false, true} {
		o := logExportOptions{filename: file, storage: remote}
		if remote {
			o.filename = "saved.csv"
		}
		var target blob.Store
		if remote {
			target = storage
		}
		err := publishOperatorFile(ctx, o.filename, target, func(dst io.Writer) error {
			if _, err := io.WriteString(dst, "partial"); err != nil {
				t.Fatal(err)
			}
			return io.ErrUnexpectedEOF
		})
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
		if body, err := os.ReadFile(file); err != nil || string(body) != "prior" {
			t.Fatal(string(body), err)
		}
	}
	if err := publishOperatorFile(ctx, file, nil, func(w io.Writer) error {
		_, err := io.WriteString(w, "complete")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 || info.Size() != 8 {
		t.Fatal(info, err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}
