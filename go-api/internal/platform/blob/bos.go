package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/baidubce/bce-sdk-go/bce"
	"github.com/baidubce/bce-sdk-go/services/bos"
	"github.com/baidubce/bce-sdk-go/services/bos/api"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type bosBucket struct {
	client *bos.Client
	bucket string
}

func openBOS() (Store, error) {
	bucket, endpoint := os.Getenv("BAIDU_OBS_BUCKET_NAME"), os.Getenv("BAIDU_OBS_ENDPOINT")
	id, secret := os.Getenv("BAIDU_OBS_ACCESS_KEY"), os.Getenv("BAIDU_OBS_SECRET_KEY")
	if bucket == "" || endpoint == "" || id == "" || secret == "" {
		return nil, errors.New("missing Baidu BOS configuration")
	}
	client, err := bos.NewClientWithConfig(bos.NewBosClientConfig(id, secret, endpoint).WithRedirectDisabled(true).WithRetryPolicy(bce.NewNoRetryPolicy()))
	if err != nil {
		return nil, errors.New("invalid Baidu BOS settings")
	}
	return bucketStore{"baidu-obs", bosBucket{client, bucket}}, nil
}
func bosError(ctx context.Context, err error, create bool) error {
	if err == nil {
		return nil
	}
	// The SDK wraps HTTP errors as strings. Preserve cancellation from the caller.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var e *bce.BceServiceError
	if errors.As(err, &e) {
		switch {
		case create && e.Code == "ObjectAlreadyExists":
			return fs.ErrExist
		case e.Code == "NoSuchKey" || e.StatusCode == 404 && (e.Code == "" || e.Code == "NotFound"):
			return fs.ErrNotExist
		case e.StatusCode == 401 || e.StatusCode == 403:
			return fs.ErrPermission
		}
	}
	return errtext.New("Baidu BOS operation failed")
}
func (s bosBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	size, err := remainingSize(src)
	if err != nil {
		return err
	}
	body, err := bce.NewBodyFromReader(checkedReader{ctx, src}, size)
	if err != nil {
		return err
	}
	_, err = s.client.PutObjectWithContext(ctx, s.bucket, key, body, &api.PutObjectArgs{ForbidOverwrite: create})
	return bosError(ctx, err, create)
}
func (s bosBucket) size(ctx context.Context, key string) (int64, error) {
	obj, err := s.client.GetObjectMetaWithContext(ctx, s.bucket, key)
	if err != nil {
		return 0, bosError(ctx, err, false)
	}
	if obj.ContentLength < 0 {
		return 0, errors.New("invalid BOS object size")
	}
	return obj.ContentLength, nil
}
func (s bosBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	obj, err := s.client.GetObjectWithContext(ctx, s.bucket, key, nil)
	if err != nil {
		return nil, 0, bosError(ctx, err, false)
	}
	return obj.Body, obj.ContentLength, nil
}
func (s bosBucket) remove(ctx context.Context, key string) error {
	// The client method supplies a background context. Pass the caller's context to the same SDK operation.
	return bosError(ctx, api.DeleteObject(s.client, s.bucket, key, "", s.client.NewBosContext(ctx)), false)
}
func (s bosBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	args := &api.ListObjectsArgs{Prefix: prefix, MaxKeys: 100}
	if !recursive {
		args.Delimiter = "/"
	}
	for {
		page, err := s.client.ListObjectsWithContext(ctx, s.bucket, args)
		if err != nil {
			return bosError(ctx, err, false)
		}
		if recursive && len(page.CommonPrefixes) > 0 || page.IsTruncated && page.NextMarker <= args.Marker {
			return ErrKey
		}
		keys := make([]string, 0, len(page.Contents))
		for _, obj := range page.Contents {
			keys = append(keys, obj.Key)
		}
		if err = visit(keys); err != nil {
			return err
		}
		if !page.IsTruncated {
			return ctx.Err()
		}
		args.Marker = page.NextMarker
	}
}
