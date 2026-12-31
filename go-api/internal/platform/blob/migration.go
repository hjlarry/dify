package blob

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
)

// MigrationTarget uses the destination's normal conditional create unless
// the operator explicitly selected overwrite.
type MigrationTarget interface {
	Store
	ReplaceFrom(context.Context, string, io.ReadSeeker) error
}

func OpenMigration(ctx context.Context, source, root string) (Store, MigrationTarget, error) {
	if source != "local" && source != "opendal" {
		return nil, nil, errors.New("expected local or opendal storage source")
	}
	if os.Getenv("STORAGE_TYPE") != "s3" {
		return nil, nil, errors.New("storage migration requires an S3 destination")
	}
	if source == "local" {
		root = "storage"
	}
	origin, err := openKind(ctx, source, root)
	if err != nil {
		return nil, nil, err
	}
	dest, err := Open(ctx, root)
	if err != nil {
		return nil, nil, err
	}
	target, ok := dest.(MigrationTarget)
	if !ok {
		return nil, nil, errors.New("unsupported storage migration target")
	}
	return origin, target, nil
}

func copyObjectBytes(ctx context.Context, w io.Writer, r io.Reader, want int64) (int64, error) {
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		size, err := io.CopyN(w, r, 1<<20)
		n += size
		if err == io.EOF {
			if want >= 0 && want != n {
				return n, errors.New("storage object size changed")
			}
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// CopyVerified reads the written object back before allowing a database
// switch. Remote sources need a private seekable spool for signed retries.
func CopyVerified(ctx context.Context, source Store, target MigrationTarget, key string, overwrite bool) error {
	stream, size, err := source.Stream(ctx, key)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	digest := sha256.New()
	reader, seekable := stream.(io.ReadSeeker)
	var output io.Writer = digest
	if !seekable {
		file, err := os.CreateTemp("", "dify-object-*")
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		if err = os.Remove(file.Name()); err != nil {
			return err
		}
		reader = file
		output = io.MultiWriter(file, digest)
	}
	size, err = copyObjectBytes(ctx, output, stream, size)
	if err != nil {
		return err
	}
	if _, err = reader.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if overwrite {
		err = target.ReplaceFrom(ctx, key, reader)
	} else {
		err = target.CreateFrom(ctx, key, reader)
	}
	if err != nil {
		return err
	}
	written, stored, err := target.Stream(ctx, key)
	if err != nil {
		return err
	}
	defer func() { _ = written.Close() }()
	if stored >= 0 && stored != size {
		return errors.New("storage object size mismatch")
	}
	verify := sha256.New()
	if _, err = copyObjectBytes(ctx, verify, written, size); err != nil {
		return err
	}
	if !bytes.Equal(verify.Sum(nil), digest.Sum(nil)) {
		return errors.New("storage object checksum mismatch")
	}
	return nil
}
