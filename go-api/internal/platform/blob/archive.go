package blob

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type SignedStore interface {
	Store
	DownloadURL(ctx context.Context, key, filename, contentType string, ttl time.Duration) (string, error)
}

// The archive endpoint uses a separate set of credentials. Never substitute
// ordinary object storage if the selected archive bucket is unavailable.
func OpenArchive(ctx context.Context, bucket string) (SignedStore, error) {
	enabled, _ := strconv.ParseBool(os.Getenv("ARCHIVE_STORAGE_ENABLED"))
	cfg := s3Config{kind: "s3", bucket: bucket,
		endpoint: os.Getenv("ARCHIVE_STORAGE_ENDPOINT"), id: os.Getenv("ARCHIVE_STORAGE_ACCESS_KEY"), secret: os.Getenv("ARCHIVE_STORAGE_SECRET_KEY"),
		region: cmp.Or(os.Getenv("ARCHIVE_STORAGE_REGION"), "auto"), style: cmp.Or(os.Getenv("ARCHIVE_STORAGE_ADDRESS_STYLE"), "path")}
	if !enabled || bucket == "" || cfg.endpoint == "" || cfg.id == "" || cfg.secret == "" {
		return nil, errors.New("archive storage not configured")
	}
	return cfg.open(ctx)
}

func (s *cloud) DownloadURL(ctx context.Context, key, filename, contentType string, ttl time.Duration) (string, error) {
	if err := validate(ctx, key); err != nil {
		return "", err
	}
	if ttl < time.Second {
		return "", errors.New("invalid download lifetime")
	}
	object := aws.String(s.prefix + key)
	if _, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: object}); err != nil {
		var response interface{ HTTPStatusCode() int }
		if errors.As(err, &response) && response.HTTPStatusCode() == 404 {
			return "", fs.ErrNotExist
		}
		return "", err
	}
	signed, err := s3.NewPresignClient(s.client).PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: object,
		ResponseContentDisposition: aws.String("attachment; filename*=UTF-8''" + url.PathEscape(filename)), ResponseContentType: aws.String(contentType)},
		func(o *s3.PresignOptions) { o.Expires = ttl })
	if err != nil {
		return "", err
	}
	return signed.URL, nil
}
