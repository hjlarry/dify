//go:build storageinterop

package blob_test

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestClickZettaStorageInterop(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("CLICKZETTA_VOLUME_SERVICE"), "http://127.0.0.1:") || os.Getenv("STORAGE_TYPE") != "clickzetta-volume" {
		t.Fatal("use the loopback volume fixture")
	}
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	ctx := t.Context()
	s, err := blob.Open(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.(io.Closer).Close()
	root := "upload_files/tenant"
	if os.Getenv("CLICKZETTA_TEST_MODE") == "dataset" {
		root = "ops_trace/tenant"
	}
	key := root + "/reference.txt"
	if data, err := s.Read(ctx, key, 100); err != nil || string(data) != "from python" {
		t.Fatal(string(data), err)
	}
	if err = s.Create(ctx, "privkeys/test/private.pem", []byte("no")); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(err)
	}
	if err = s.Replace(ctx, key, []byte("from go")); err != nil {
		t.Fatal(err)
	}
	if data, err := s.Read(ctx, key, 100); err != nil || string(data) != "from go" {
		t.Fatal(string(data), err)
	}
	fresh := root + "/9e7a001c-3938-47aa-962e-98393c8342d5.txt"
	if err = blob.SaveGenerated(ctx, s, fresh, []byte("upload")); err != nil {
		t.Fatal(err)
	}
	if data, err := s.Read(ctx, fresh, 100); err != nil || string(data) != "upload" {
		t.Fatal(data, err)
	}
	if err = s.Remove(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	nested := root + "/deep/test.dat"
	if err = blob.SaveGeneratedFrom(ctx, s, nested, strings.NewReader("nested")); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CLICKZETTA_TEST_MODE") == "table" {
		if _, err = s.ListTree(ctx, root); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatal("ambiguous listing", err)
		}
	} else {
		if keys, err := s.ListTree(ctx, root); err != nil || len(keys) != 2 {
			t.Fatal(keys, err)
		}
		var names []string
		if err := s.Visit(ctx, root, func(p []string) error { names = append(names, p...); return nil }); err != nil || len(names) != 1 || names[0] != "reference.txt" {
			t.Fatal(err, names)
		}
	}
	if err = s.Remove(ctx, nested); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Size(ctx, nested); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("temporary files", files, err)
	}
}
