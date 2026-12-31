package usecase

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestSpaceObjectLifecycle(t *testing.T) {
	ctx := t.Context()
	f := Files{Objects: blob.Local{Root: t.TempDir()}}
	if !f.SpaceStorageHealthy(ctx) {
		t.Fatal("empty store")
	}
	for _, key := range []string{"t/one/a", "t/one/c", "t/two/d", "t/one/b", "t/one2/a", "t/one/书"} {
		m, err := f.PutSpaceObject(ctx, key, []byte(key), map[string]string{"stage": "loaded"}, nil, nil)
		if err != nil || m.Key != key || m.Size != int64(len(key)) || m.ContentType != nil {
			t.Fatal(key, m, err)
		}
	}
	p, err := f.ListSpaceObjects(ctx, "t/one/", nil, 2)
	if err != nil || len(p.Objects) != 2 || p.Objects[0].Key != "t/one/a" || p.NextCursor == nil || *p.NextCursor != "t/one/b" {
		t.Fatal(p, err)
	}
	p, err = f.ListSpaceObjects(ctx, "t/one/", p.NextCursor, 2)
	if err != nil || len(p.Objects) != 2 || p.Objects[0].Key != "t/one/c" || p.Objects[1].Key != "t/one/书" || p.NextCursor != nil {
		t.Fatal(p, err)
	}
	p, err = f.ListSpaceObjects(ctx, "t/one", nil, 100)
	if err != nil || len(p.Objects) != 5 {
		t.Fatal(p, err)
	}
	after := "t/two/a"
	if _, err := f.ListSpaceObjects(ctx, "t/one", &after, 1); !errors.Is(err, domain.ErrSpaceObjectRequest) {
		t.Fatal(err)
	}
	for _, prefix := range []string{"../", "t//", "/", "  ", "t/./a"} {
		if _, err := f.ListSpaceObjects(ctx, prefix, nil, 1); !errors.Is(err, domain.ErrSpaceObjectRequest) {
			t.Fatal(prefix, err)
		}
	}
	const key = "t/one/a"
	obj, r, err := f.StreamSpaceObject(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(raw) != key || obj.Metadata["stage"] != "loaded" {
		t.Fatal(obj, err)
	}
	for range 2 {
		if err := f.DeleteSpaceObject(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.SpaceObject(ctx, key); !errors.Is(err, domain.ErrSpaceObjectMissing) {
		t.Fatal(err)
	}
}

type brokenObjects struct{ blob.Store }

func (b brokenObjects) Replace(ctx context.Context, key string, data []byte) error {
	if strings.HasPrefix(key, "knowledge-fs/object-metadata/") {
		return fs.ErrPermission
	}
	return b.Store.Replace(ctx, key, data)
}
func (b brokenObjects) ListTree(context.Context, string) ([]string, error) {
	return nil, fs.ErrPermission
}

func TestSpaceObjectCleanup(t *testing.T) {
	ctx := t.Context()
	store := blob.Local{Root: t.TempDir()}
	f := Files{Objects: brokenObjects{store}}
	if _, err := f.PutSpaceObject(ctx, "a", []byte("abc"), map[string]string{}, nil, nil); !errors.Is(err, domain.ErrSpaceStorage) {
		t.Fatal(err)
	}
	if _, err := store.Size(ctx, domain.SpaceObjectRoot+"a"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("incomplete publication", err)
	}
	if _, err := f.ListSpaceObjects(ctx, "", nil, 100); !errors.Is(err, domain.ErrSpaceStorage) || f.SpaceStorageHealthy(ctx) {
		t.Fatal("unavailable listing", err)
	}
}

func TestSpaceObjectLegacyUpload(t *testing.T) {
	ctx := t.Context()
	store := blob.Local{Root: t.TempDir()}
	f := Files{Objects: store}
	const key = "namespaces/tenant/spaces/kb/uploads/session/source"
	const path = "upload_files/tenant/file"
	if err := store.Create(ctx, path, []byte("content")); err != nil {
		t.Fatal(err)
	}
	obj, err := domain.NewSpaceObject(key, []byte("content"), map[string]string{"tenant_id": "tenant"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	obj.Source = path
	if err = f.saveSpaceObject(ctx, obj, nil); err != nil {
		t.Fatal(err)
	}
	if size, err := store.Size(ctx, domain.SpaceObjectRoot+key); err != nil || size != 0 {
		t.Fatal("copied source", size, err)
	}
	_, r, err := f.StreamSpaceObject(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(body) != "content" {
		t.Fatal(err, string(body))
	}
	if err := store.Replace(ctx, path, []byte("short")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SpaceObject(ctx, key); !errors.Is(err, domain.ErrSpaceCorrupt) {
		t.Fatal("size", err)
	}
	if err := f.DeleteSpaceObject(ctx, key); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, domain.SpaceObjectRoot + key, domain.SpaceSidecarPath(key)} {
		if _, err := store.Size(ctx, p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(p, err)
		}
	}
	if err := store.Create(ctx, domain.SpaceObjectRoot+key, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SpaceObject(ctx, key); !errors.Is(err, domain.ErrSpaceCorrupt) {
		t.Fatal("missing metadata", err)
	}
}
