package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/volcengine/ve-tos-golang-sdk/v2/tos"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type tosBucket struct {
	client *tos.ClientV2
	bucket string
}

func openTOS() (Store, error) {
	name := os.Getenv("VOLCENGINE_TOS_BUCKET_NAME")
	id, secret := os.Getenv("VOLCENGINE_TOS_ACCESS_KEY"), os.Getenv("VOLCENGINE_TOS_SECRET_KEY")
	endpoint, region := os.Getenv("VOLCENGINE_TOS_ENDPOINT"), os.Getenv("VOLCENGINE_TOS_REGION")
	if name == "" || id == "" || secret == "" || endpoint == "" || region == "" {
		return nil, errors.New("missing Volcengine TOS settings")
	}
	client, err := tos.NewClientV2(endpoint, tos.WithRegion(region), tos.WithCredentials(tos.NewStaticCredentials(id, secret)))
	if err != nil {
		return nil, errors.New("invalid Volcengine TOS settings")
	}
	return bucketStore{"volcengine-tos", tosBucket{client, name}}, nil
}

func tosError(err error, create bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var e *tos.TosServerError
	if errors.As(err, &e) {
		switch {
		case create && e.Code == "FileAlreadyExists":
			return fs.ErrExist
		case e.Code == "NoSuchKey" || e.StatusCode == 404 && e.Code == "":
			return fs.ErrNotExist
		case e.StatusCode == 401 || e.StatusCode == 403:
			return fs.ErrPermission
		}
	}
	return errtext.New("Volcengine TOS operation failed")
}

func (s tosBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	_, err := s.client.PutObjectV2(ctx, &tos.PutObjectV2Input{
		PutObjectBasicInput: tos.PutObjectBasicInput{Bucket: s.bucket, Key: key, ForbidOverwrite: create},
		Content:             src,
	})
	return tosError(err, create)
}
func (s tosBucket) size(ctx context.Context, key string) (int64, error) {
	out, err := s.client.HeadObjectV2(ctx, &tos.HeadObjectV2Input{Bucket: s.bucket, Key: key})
	if err != nil {
		return 0, tosError(err, false)
	}
	if out.ContentLength < 0 || out.Header.Get("Content-Length") == "" {
		return 0, errors.New("missing TOS object size")
	}
	return out.ContentLength, nil
}
func (s tosBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	out, err := s.client.GetObjectV2(ctx, &tos.GetObjectV2Input{Bucket: s.bucket, Key: key})
	if err != nil {
		return nil, 0, tosError(err, false)
	}
	length := out.ContentLength
	if out.Header.Get("Content-Length") == "" {
		length = -1
	}
	return out.Content, length, nil
}
func (s tosBucket) remove(ctx context.Context, key string) error {
	_, err := s.client.DeleteObjectV2(ctx, &tos.DeleteObjectV2Input{Bucket: s.bucket, Key: key})
	return tosError(err, false)
}
func (s tosBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	req := &tos.ListObjectsType2Input{Bucket: s.bucket, Prefix: prefix, MaxKeys: 100, ListOnlyOnce: true}
	if !recursive {
		req.Delimiter = "/"
	}
	seen := map[string]bool{}
	for {
		page, err := s.client.ListObjectsType2(ctx, req)
		if err != nil {
			return tosError(err, false)
		}
		next := page.NextContinuationToken
		if recursive && len(page.CommonPrefixes) > 0 || page.IsTruncated && (next == "" || seen[next]) {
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
		seen[next] = true
		req.ContinuationToken = next
	}
}
