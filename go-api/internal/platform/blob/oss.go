package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type aliyunBucket struct {
	bucket *oss.Bucket
	prefix string
}

func openAliyun() (Store, error) {
	name := os.Getenv("ALIYUN_OSS_BUCKET_NAME")
	endpoint := os.Getenv("ALIYUN_OSS_ENDPOINT")
	id, secret := os.Getenv("ALIYUN_OSS_ACCESS_KEY"), os.Getenv("ALIYUN_OSS_SECRET_KEY")
	if endpoint == "" || name == "" || id == "" || secret == "" {
		return nil, errors.New("missing Aliyun OSS settings")
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	opts := []oss.ClientOption{oss.Timeout(30, 120)}
	if os.Getenv("ALIYUN_OSS_AUTH_VERSION") == "v4" {
		region := os.Getenv("ALIYUN_OSS_REGION")
		if region == "" {
			return nil, errtext.New("Aliyun OSS v4 requires a region")
		}
		opts = append(opts, oss.AuthVersion(oss.AuthV4), oss.Region(region))
	}
	if cloudbox := os.Getenv("ALIYUN_CLOUDBOX_ID"); cloudbox != "" {
		opts = append(opts, oss.CloudBoxId(cloudbox))
	}
	client, err := oss.New(endpoint, id, secret, opts...)
	if err != nil {
		return nil, errors.New("invalid Aliyun OSS configuration")
	}
	b, err := client.Bucket(name)
	if err != nil {
		return nil, errors.New("invalid Aliyun OSS bucket")
	}
	prefix := os.Getenv("ALIYUN_OSS_PATH")
	// The Python adapter uses posixpath.join. Keep configured leading slashes.
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return bucketStore{"aliyun-oss", aliyunBucket{b, prefix}}, nil
}

func aliyunError(err error, create bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var e oss.ServiceError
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
	return errtext.New("Aliyun OSS operation failed")
}

func (s aliyunBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	opts := []oss.Option{oss.WithContext(ctx)}
	if create {
		opts = append(opts, oss.ForbidOverWrite(true))
	}
	return aliyunError(s.bucket.PutObject(s.prefix+key, src, opts...), create)
}
func (s aliyunBucket) size(ctx context.Context, key string) (int64, error) {
	h, err := s.bucket.GetObjectDetailedMeta(s.prefix+key, oss.WithContext(ctx))
	if err != nil {
		return 0, aliyunError(err, false)
	}
	n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("invalid Aliyun OSS object size")
	}
	return n, nil
}
func (s aliyunBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	var h http.Header
	reader, err := s.bucket.GetObject(s.prefix+key, oss.WithContext(ctx), oss.GetResponseHeader(&h))
	if err != nil {
		return nil, 0, aliyunError(err, false)
	}
	n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64)
	if err != nil || n < 0 {
		n = -1
	}
	return reader, n, nil
}
func (s aliyunBucket) remove(ctx context.Context, key string) error {
	return aliyunError(s.bucket.DeleteObject(s.prefix+key, oss.WithContext(ctx)), false)
}
func (s aliyunBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	opts := []oss.Option{oss.WithContext(ctx), oss.Prefix(s.prefix + prefix), oss.MaxKeys(100)}
	if !recursive {
		opts = append(opts, oss.Delimiter("/"))
	}
	marker := ""
	for {
		page, err := s.bucket.ListObjects(append(opts, oss.Marker(marker))...)
		if err != nil {
			return aliyunError(err, false)
		}
		if recursive && len(page.CommonPrefixes) > 0 || page.IsTruncated && page.NextMarker <= marker {
			return ErrKey
		}
		names := make([]string, 0, len(page.Objects))
		for _, obj := range page.Objects {
			key, ok := strings.CutPrefix(obj.Key, s.prefix)
			if !ok {
				return ErrKey
			}
			names = append(names, key)
		}
		if err = visit(names); err != nil {
			return err
		}
		if !page.IsTruncated {
			return ctx.Err()
		}
		marker = page.NextMarker
	}
}
