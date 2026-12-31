package usecase

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

// Only the trusted external process uses the object namespace. Dify supplies
// its configured storage, while the external service owns logical key versions.
func (f Files) PutSpaceObject(ctx context.Context, key string, body []byte, metadata map[string]string, contentType, checksum *string) (domain.SpaceObject, error) {
	obj, err := domain.NewSpaceObject(key, body, metadata, contentType, checksum)
	if err != nil {
		return domain.SpaceObject{}, err
	}
	return obj, f.saveSpaceObject(ctx, obj, body)
}

func (f Files) saveSpaceObject(ctx context.Context, obj domain.SpaceObject, body []byte) error {
	sidecar, err := obj.Sidecar()
	if err != nil {
		return err
	}
	dataPath := domain.SpaceObjectRoot + obj.Key
	if err := f.Objects.Replace(ctx, dataPath, body); err != nil {
		return domain.ErrSpaceStorage
	}
	if err := f.Objects.Replace(ctx, domain.SpaceSidecarPath(obj.Key), sidecar); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = f.Objects.Remove(cleanup, dataPath)
		return domain.ErrSpaceStorage
	}
	return nil
}

// SpaceObject reads the portable record next to the object. A missing marker
// means not found. A marker without its metadata indicates damaged storage.
func (f Files) SpaceObject(ctx context.Context, key string) (domain.SpaceObject, error) {
	return f.spaceRecord(ctx, key, true)
}

func (f Files) spaceRecord(ctx context.Context, key string, checkSize bool) (domain.SpaceObject, error) {
	var empty domain.SpaceObject
	key, err := domain.SpaceObjectKey(key)
	if err != nil {
		return empty, err
	}
	size, err := f.Objects.Size(ctx, domain.SpaceObjectRoot+key)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, domain.ErrSpaceObjectMissing
	}
	if err != nil {
		return empty, domain.ErrSpaceStorage
	}
	// 64 metadata entries with up to 1088 UTF-8 bytes each fit even when
	// every byte is represented as a six-character JSON escape.
	raw, err := f.Objects.Read(ctx, domain.SpaceSidecarPath(key), 512<<10)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, blob.ErrSize) {
		return empty, domain.ErrSpaceCorrupt
	}
	if err != nil {
		return empty, domain.ErrSpaceStorage
	}
	obj, err := domain.ReadSpaceSidecar(key, raw)
	if err != nil {
		return empty, err
	}
	if !checkSize {
		return obj, nil
	}
	if obj.Source != "" {
		size, err = f.Objects.Size(ctx, obj.Source)
		if errors.Is(err, fs.ErrNotExist) {
			return empty, domain.ErrSpaceCorrupt
		}
		if err != nil {
			return empty, domain.ErrSpaceStorage
		}
	}
	if size != obj.Size {
		return empty, domain.ErrSpaceCorrupt
	}
	return obj, nil
}

func (f Files) StreamSpaceObject(ctx context.Context, key string) (domain.SpaceObject, io.ReadCloser, error) {
	obj, err := f.SpaceObject(ctx, key)
	if err != nil {
		return domain.SpaceObject{}, nil, err
	}
	return f.streamSpaceRecord(ctx, obj)
}

func (f Files) streamSpaceRecord(ctx context.Context, obj domain.SpaceObject) (domain.SpaceObject, io.ReadCloser, error) {
	path := obj.Source
	if path == "" {
		path = domain.SpaceObjectRoot + obj.Key
	}
	body, size, err := f.Objects.Stream(ctx, path)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.SpaceObject{}, nil, domain.ErrSpaceCorrupt
	}
	if err != nil {
		return domain.SpaceObject{}, nil, domain.ErrSpaceStorage
	}
	if size >= 0 && size != obj.Size {
		_ = body.Close()
		return domain.SpaceObject{}, nil, domain.ErrSpaceCorrupt
	}
	return obj, body, nil
}

func (f Files) DeleteSpaceObject(ctx context.Context, key string) error {
	key, err := domain.SpaceObjectKey(key)
	if err != nil {
		return err
	}
	obj, err := f.spaceRecord(ctx, key, false)
	if err != nil && !errors.Is(err, domain.ErrSpaceObjectMissing) {
		return err
	}
	for _, path := range []string{obj.Source, domain.SpaceObjectRoot + key, domain.SpaceSidecarPath(key)} {
		if path != "" {
			if err := f.Objects.Remove(ctx, path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return domain.ErrSpaceStorage
			}
		}
	}
	return nil
}

type SpaceObjectPage struct {
	Objects    []domain.SpaceObject `json:"objects"`
	NextCursor *string              `json:"nextCursor"`
}

func (f Files) ListSpaceObjects(ctx context.Context, prefix string, cursor *string, limit int) (SpaceObjectPage, error) {
	var page SpaceObjectPage
	if limit < 1 || limit > 100 {
		return page, domain.ErrSpaceObjectRequest
	}
	if prefix != "" {
		prefix = strings.TrimSpace(prefix)
		if _, err := domain.SpaceObjectKey(strings.TrimSuffix(prefix, "/")); err != nil {
			return page, err
		}
	}
	after := ""
	if cursor != nil {
		var err error
		after, err = domain.SpaceObjectKey(*cursor)
		if err != nil || !strings.HasPrefix(after, prefix) {
			return page, domain.ErrSpaceObjectRequest
		}
	}
	dir := strings.TrimSuffix(domain.SpaceObjectRoot+prefix[:strings.LastIndexByte(prefix, '/')+1], "/")
	paths, err := f.Objects.ListTree(ctx, dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return page, domain.ErrSpaceStorage
	}
	slices.Sort(paths)
	page.Objects = []domain.SpaceObject{}
	previous := ""
	matched := 0
	for _, p := range paths {
		key, ok := strings.CutPrefix(p, domain.SpaceObjectRoot)
		if !ok || !strings.HasPrefix(key, prefix) || key <= after || key == previous {
			continue
		}
		if matched == limit {
			if n := len(page.Objects); n > 0 {
				page.NextCursor = &page.Objects[n-1].Key
			}
			break
		}
		previous = key
		matched++
		obj, err := f.SpaceObject(ctx, key)
		if errors.Is(err, domain.ErrSpaceObjectMissing) {
			continue
		}
		if err != nil {
			return SpaceObjectPage{}, err
		}
		page.Objects = append(page.Objects, obj)
	}
	return page, nil
}

func (f Files) SpaceStorageHealthy(ctx context.Context) bool {
	_, err := f.Objects.ListTree(ctx, "knowledge-fs/health-capability")
	return err == nil || errors.Is(err, fs.ErrNotExist)
}
