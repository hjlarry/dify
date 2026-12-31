package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
)

func TestAppMigrationOutput(t *testing.T) {
	file := filepath.Join(t.TempDir(), "nested", "config.json")
	err := writeOperatorFile(t.Context(), file, nil, false, func(w io.Writer) error {
		if _, err := w.Write([]byte("sensitive")); err != nil {
			return err
		}
		return os.WriteFile(file, []byte("other"), 0600)
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "other" {
		t.Fatal(string(b), err)
	}
	if err = writeMigrationJSON(t.Context(), file, false, migration.Template()); err == nil {
		t.Fatal("overwrote existing file")
	}
	if err = writeMigrationJSON(t.Context(), file, true, migration.Template()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
}

type failFirstOutput struct{ failed bool }

func (w *failFirstOutput) Write(data []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, io.ErrClosedPipe
	}
	return len(data), nil
}

func TestMigrationOutputFailure(t *testing.T) {
	input := strings.NewReader("y\ny\n\n\n")
	console := newOperatorConsole(input, &failFirstOutput{})
	var selection migration.Selection
	if err := console.migrationOptions(t.Context(), &selection); !errors.Is(err, io.ErrClosedPipe) || selection.Secrets || int64(input.Len()) != input.Size() {
		t.Fatal("read confirmation without displaying the disclosure", err)
	}
	if err := printImportResult(&failFirstOutput{}, migration.ImportResult{}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("lost import report error", err)
	}
	if err := printMigrationReport(&failFirstOutput{}, migration.Report{{Kind: "app", Status: "created"}}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("lost migration report error", err)
	}
}
