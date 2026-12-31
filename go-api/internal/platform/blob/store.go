// Package blob implements the configured deployment's object store. Keys
// always come from the owning application service, never from HTTP paths.
package blob

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

var (
	ErrKey  = errors.New("invalid storage key")
	ErrSize = errors.New("storage object exceeds the size limit")
)

type Store interface {
	Kind() string
	Create(ctx context.Context, key string, content []byte) error
	// CreateFrom publishes a seekable file without loading its contents into memory.
	CreateFrom(ctx context.Context, key string, source io.ReadSeeker) error
	// Replace atomically publishes an updated object at a previously authorized key.
	Replace(ctx context.Context, key string, content []byte) error
	// Size checks a stored object without fetching its contents.
	Size(ctx context.Context, key string) (int64, error)
	// Stream returns an owned reader and the object size (-1 if unknown).
	// The caller closes it and enforces the download's byte limit.
	Stream(ctx context.Context, key string) (io.ReadCloser, int64, error)
	Read(ctx context.Context, key string, limit int64) ([]byte, error)
	Remove(ctx context.Context, key string) error
	// Visit batches the names of immediate files under a directory, excluding subdirectories.
	Visit(ctx context.Context, dir string, visit func([]string) error) error
	// ListTree returns complete keys for a bounded prefix, including nested files.
	// A malformed listing must fail before a caller can start deleting files.
	ListTree(ctx context.Context, dir string) ([]string, error)
}

func validate(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if key == "." || !fs.ValidPath(key) || strings.ContainsAny(key, "\\\x00") {
		return ErrKey
	}
	return nil
}

func readBounded(ctx context.Context, s Store, key string, limit int64) ([]byte, error) {
	r, size, err := s.Stream(ctx, key)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	if limit < 0 || size > limit {
		return nil, ErrSize
	}
	var result []byte
	buf := make([]byte, 32<<10)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := r.Read(buf)
		if int64(n) > limit-int64(len(result)) {
			return nil, ErrSize
		}
		result = append(result, buf[:n]...)
		if err == io.EOF {
			return result, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

type Local struct {
	Root, StorageType string
	// SyncBeforePublish flushes durable material before linking its final name.
	SyncBeforePublish bool
}

func (l Local) Kind() string {
	if l.StorageType == "" {
		return "local"
	}
	return l.StorageType
}

func (l Local) Create(ctx context.Context, key string, content []byte) error {
	return l.CreateFrom(ctx, key, bytes.NewReader(content))
}
func (l Local) CreateFrom(ctx context.Context, key string, source io.ReadSeeker) error {
	return l.put(ctx, key, source, false)
}
func (l Local) Replace(ctx context.Context, key string, content []byte) error {
	return l.put(ctx, key, bytes.NewReader(content), true)
}

type checkedReader struct {
	context.Context
	io.Reader
}

func (r checkedReader) Read(b []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(b)
}

func (l Local) put(ctx context.Context, key string, content io.Reader, replace bool) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	if err := os.MkdirAll(l.Root, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(l.Root)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err = root.MkdirAll(path.Dir(key), 0700); err != nil {
		return err
	}
	// A competing status poll can open the object as soon as it appears.
	staging := path.Join(path.Dir(key), ".upload-"+rand.Text())
	file, err := root.OpenFile(staging, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(staging) }()
	_, err = io.Copy(file, checkedReader{ctx, content})
	if err == nil && l.SyncBeforePublish {
		err = file.Sync()
	}
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if replace {
		return root.Rename(staging, key)
	}
	return root.Link(staging, key)
}
func (l Local) Read(ctx context.Context, key string, limit int64) ([]byte, error) {
	return readBounded(ctx, l, key, limit)
}

func (l Local) Size(ctx context.Context, key string) (int64, error) {
	if err := validate(ctx, key); err != nil {
		return 0, err
	}
	root, err := os.OpenRoot(l.Root)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	st, err := root.Stat(key)
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() {
		return 0, ErrKey
	}
	return st.Size(), nil
}

func (l Local) Stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	if err := validate(ctx, key); err != nil {
		return nil, 0, err
	}
	file, err := os.OpenInRoot(l.Root, key)
	if err != nil {
		return nil, 0, err
	}
	st, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, 0, err
	}
	if !st.Mode().IsRegular() {
		_ = file.Close()
		return nil, 0, ErrKey
	}
	return file, st.Size(), nil
}

func (l Local) Remove(ctx context.Context, key string) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	root, err := os.OpenRoot(l.Root)
	if err == nil {
		defer func() { _ = root.Close() }()
		err = root.Remove(key)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (l Local) Visit(ctx context.Context, dir string, visit func([]string) error) error {
	if err := validate(ctx, dir); err != nil {
		return err
	}
	root, err := os.OpenRoot(l.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrKey
	}
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := f.ReadDir(100)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var names []string
		for _, entry := range entries {
			if entry.Type().IsRegular() && validate(ctx, entry.Name()) == nil {
				names = append(names, entry.Name())
			}
		}
		if len(names) != 0 {
			if err := visit(names); err != nil {
				return err
			}
		}
	}
}

func (l Local) ListTree(ctx context.Context, dir string) ([]string, error) {
	if err := validate(ctx, dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(l.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var keys []string
	err = fs.WalkDir(root.FS(), dir, func(key string, entry fs.DirEntry, err error) error {
		if err != nil {
			if key == dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if err := validate(ctx, key); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || key == dir {
			return ErrKey
		}
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}
