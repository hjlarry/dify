package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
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
