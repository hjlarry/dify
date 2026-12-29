package repo_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
	"github.com/langgenius/dify/go-api/internal/skill/repo"
)

func packageStore(t *testing.T) (*repo.Store, domain.Scope, string) {
	t.Helper()
	s, sc := setup(t)
	dir := t.TempDir()
	s.Objects = blob.Local{Root: dir}
	s.Limits = domain.Limits{Entries: 32, Bytes: 8192, Archive: 4096}
	return s, sc, dir
}
func zipData(t *testing.T, name, desc string, binary []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for path, data := range map[string][]byte{"pkg/SKILL.md": []byte("---\nname: " + name + "\ndescription: " + desc + "\n---\nBody\n"), "pkg/images/icon.bin": binary} {
		w, err := z.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type interceptUpload struct {
	blob.Store
	before func()
}

func (s interceptUpload) Create(ctx context.Context, key string, data []byte) error {
	s.before()
	return s.Store.Create(ctx, key, data)
}

func TestSkillImportOverwrite(t *testing.T) {
	s, sc, dir := packageStore(t)
	ctx := t.Context()
	files := func(n int) {
		t.Helper()
		count := 0
		err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				count++
			}
			return err
		})
		if err != nil || count != n {
			t.Fatalf("objects=%d want %d, %v", count, n, err)
		}
	}
	binary := []byte{0x88, 0, 44}
	data := zipData(t, "word-doc", "Hello", binary)
	d, err := s.Import(ctx, sc, data)
	if err != nil || d.Display != "Word Doc" || len(d.Files) != 3 || d.Files[2].Tool == nil {
		t.Fatal(d, err)
	}
	files(1)
	var failure *domain.Failure
	if _, err = s.Import(ctx, sc, data); !errors.As(err, &failure) || failure.Code != "skill_name_conflict" || failure.Details["name"] != d.Name {
		t.Fatal(err)
	}
	files(1)
	if _, err = s.Overwrite(ctx, sc, d.ID, new(int64), data); !errors.As(err, &failure) || failure.Status != 409 {
		t.Fatal(err)
	}
	if _, err = s.Overwrite(ctx, sc, d.ID, &d.Updated, zipData(t, "other", "OK", binary)); !errors.As(err, &failure) || failure.Code != "skill_name_mismatch" {
		t.Fatal(err)
	}
	icon := "🤖"
	edit, err := s.Edit(ctx, sc, d.ID, domain.Metadata{Icon: &icon, Tags: []string{"tech"}})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := s.Overwrite(ctx, sc, d.ID, &edit.Updated, zipData(t, d.Name, "Modified", binary))
	if err != nil || updated.Icon != icon || updated.Tags[0] != "tech" || updated.Description != "Modified" || *updated.Files[2].Tool != *d.Files[2].Tool {
		t.Fatal(updated, err)
	}
	files(1)
	name, z, err := s.ExportDraft(ctx, sc, d.ID)
	if err != nil || name != "word-doc.zip" {
		t.Fatal(name, err)
	}
	pkg, err := domain.ReadPackage(z, s.Limits)
	if err != nil || !bytes.Equal(pkg.Payloads["images/icon.bin"], binary) {
		t.Fatal(pkg, err)
	}
	// A replaced object invalidates the apparently identical draft digest.
	var key string
	if err = s.Pool.QueryRow(ctx, "SELECT file_key FROM tool_files WHERE id=$1", *updated.Files[2].Tool).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, key), []byte{0, 2, 4}, 0600); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.Overwrite(ctx, sc, d.ID, nil, data)
	if err != nil || *fresh.Files[2].Tool == *updated.Files[2].Tool {
		t.Fatal(fresh, err)
	}
	files(2)
	display := "New display"
	s.Objects = interceptUpload{s.Objects, func() {
		if _, err := s.Edit(ctx, sc, d.ID, domain.Metadata{Display: &display}); err != nil {
			t.Fatal(err)
		}
	}}
	if _, err = s.Overwrite(ctx, sc, d.ID, &fresh.Updated, zipData(t, d.Name, "Should fail", []byte{0, 5})); !errors.As(err, &failure) || failure.Status != 409 {
		t.Fatal(err)
	}
	after, err := s.Draft(ctx, sc, d.ID)
	if err != nil || after.Display != display || after.Description != fresh.Description || *after.Files[2].Tool != *fresh.Files[2].Tool {
		t.Fatal(after, err)
	}
	files(2)
}
