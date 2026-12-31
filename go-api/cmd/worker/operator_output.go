package main

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"io"
	"os"
	"path/filepath"
)

// Build private operator exports beside the destination, then publish the
// complete file. Never expose a partial migration manifest or log.
func publishOperatorFile(ctx context.Context, filename string, storage blob.Store, write func(io.Writer) error) error {
	return writeOperatorFile(ctx, filename, storage, true, write)
}

func writeOperatorFile(ctx context.Context, filename string, storage blob.Store, overwrite bool, write func(io.Writer) error) error {
	var dir string
	if storage == nil {
		dir = filepath.Dir(filename)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	file, err := os.CreateTemp(dir, ".dify-export-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	if err = write(file); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if storage != nil {
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		return storage.CreateFrom(ctx, filename, file)
	}
	if err = file.Close(); err != nil {
		return err
	}
	if !overwrite {
		// Atomic create-if-absent also protects a path created during export.
		return os.Link(file.Name(), filename)
	}
	return os.Rename(file.Name(), filename)
}
