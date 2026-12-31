package blob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"strings"
)

func loopbackHTTP(u *url.URL) bool {
	return u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
}

// Bucket drivers receive validated object keys, never filesystem paths.
// A conditional write must fail atomically when another worker created the key.
type bucketDriver interface {
	put(context.Context, string, io.ReadSeeker, bool) error
	size(context.Context, string) (int64, error)
	stream(context.Context, string) (io.ReadCloser, int64, error)
	remove(context.Context, string) error
	list(context.Context, string, bool, func([]string) error) error
}

type bucketStore struct {
	kind   string
	driver bucketDriver
}

func (s bucketStore) Close() error {
	if c, ok := s.driver.(io.Closer); ok {
		return c.Close()
	}
	return nil
}
func (s bucketStore) Kind() string { return s.kind }
func (s bucketStore) Create(ctx context.Context, key string, data []byte) error {
	return s.CreateFrom(ctx, key, bytes.NewReader(data))
}
func (s bucketStore) CreateFrom(ctx context.Context, key string, source io.ReadSeeker) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	return s.driver.put(ctx, key, source, true)
}

// SaveGenerated is for new objects whose keys contain a freshly generated
// random ID. Use Store.Create for reserved keys, retries and other cases
// that depend on exclusive creation.
func SaveGenerated(ctx context.Context, s Store, key string, data []byte) error {
	if _, ok := s.(bucketStore); ok {
		return SaveGeneratedFrom(ctx, s, key, bytes.NewReader(data))
	}
	return s.Create(ctx, key, data)
}

// SaveGeneratedFrom is the seekable variant of SaveGenerated.
func SaveGeneratedFrom(ctx context.Context, s Store, key string, source io.ReadSeeker) error {
	if b, ok := s.(bucketStore); ok && b.kind == "clickzetta-volume" {
		if err := validate(ctx, key); err != nil {
			return err
		}
		if strings.HasPrefix(key, "privkeys/") {
			return errors.ErrUnsupported
		}
		return b.driver.put(ctx, key, source, false)
	}
	return s.CreateFrom(ctx, key, source)
}

func (s bucketStore) Replace(ctx context.Context, key string, data []byte) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	return s.driver.put(ctx, key, bytes.NewReader(data), false)
}
func (s bucketStore) Size(ctx context.Context, key string) (int64, error) {
	if err := validate(ctx, key); err != nil {
		return 0, err
	}
	return s.driver.size(ctx, key)
}
func (s bucketStore) Stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	if err := validate(ctx, key); err != nil {
		return nil, 0, err
	}
	return s.driver.stream(ctx, key)
}
func (s bucketStore) Read(ctx context.Context, key string, limit int64) ([]byte, error) {
	return readBounded(ctx, s, key, limit)
}
func (s bucketStore) Remove(ctx context.Context, key string) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	err := s.driver.remove(ctx, key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
func (s bucketStore) Visit(ctx context.Context, dir string, visit func([]string) error) error {
	return s.list(ctx, dir, false, visit)
}
func (s bucketStore) ListTree(ctx context.Context, dir string) ([]string, error) {
	var keys []string
	err := s.list(ctx, dir, true, func(names []string) error { keys = append(keys, names...); return nil })
	if err != nil {
		return nil, err
	}
	return keys, nil
}
func (s bucketStore) list(ctx context.Context, dir string, recursive bool, visit func([]string) error) error {
	if err := validate(ctx, dir); err != nil {
		return err
	}
	prefix := dir + "/"
	return s.driver.list(ctx, prefix, recursive, func(page []string) error {
		var names []string
		for _, key := range page {
			name, ok := strings.CutPrefix(key, prefix)
			if !ok || validate(ctx, name) != nil {
				return ErrKey
			}
			if recursive {
				names = append(names, key)
			} else if !strings.Contains(name, "/") {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			return visit(names)
		}
		return ctx.Err()
	})
}

func remainingSize(src io.ReadSeeker) (int64, error) {
	start, err := src.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	end, err := src.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if _, err = src.Seek(start, io.SeekStart); err != nil {
		return 0, err
	}
	if start < 0 || end < start {
		return 0, errors.New("invalid upload size")
	}
	return end - start, nil
}
