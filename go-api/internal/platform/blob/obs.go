package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/huaweicloud/huaweicloud-sdk-go-obs/obs"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type obsBucket struct {
	name, id, secret, endpoint string
	pathStyle                  bool
	http                       *http.Client
}

func openOBS(ctx context.Context) (Store, error) {
	s := obsBucket{name: os.Getenv("HUAWEI_OBS_BUCKET_NAME"), id: os.Getenv("HUAWEI_OBS_ACCESS_KEY"), secret: os.Getenv("HUAWEI_OBS_SECRET_KEY"), endpoint: os.Getenv("HUAWEI_OBS_SERVER")}
	if s.name == "" || s.id == "" || s.secret == "" || s.endpoint == "" {
		return nil, errors.New("missing Huawei OBS settings")
	}
	if v := os.Getenv("HUAWEI_OBS_PATH_STYLE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, errors.New("invalid Huawei OBS path style")
		}
		s.pathStyle = b
	}
	s.http = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if _, err := s.client(ctx); err != nil {
		return nil, err
	}
	return bucketStore{"huawei-obs", s}, nil
}

// The OBS SDK binds the request context at construction. Share the connection
// pool, but keep cancellation local to each operation.
func (s obsBucket) client(ctx context.Context) (*obs.ObsClient, error) {
	c, err := obs.New(s.id, s.secret, s.endpoint, obs.WithHttpClient(s.http), obs.WithRequestContext(ctx), obs.WithPathStyle(s.pathStyle), obs.WithMaxRetryCount(0), obs.WithMaxRedirectCount(0))
	if err != nil {
		return nil, errors.New("invalid Huawei OBS settings")
	}
	return c, nil
}
func obsError(ctx context.Context, err error, create bool) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var e obs.ObsError
	if errors.As(err, &e) {
		switch {
		case create && e.Code == "ObjectAlreadyExists":
			return fs.ErrExist
		case e.Code == "NoSuchKey" || e.StatusCode == 404 && e.Code == "":
			return fs.ErrNotExist
		case e.StatusCode == 401 || e.StatusCode == 403:
			return fs.ErrPermission
		}
	}
	return errtext.New("Huawei OBS operation failed")
}
func (s obsBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	c, err := s.client(ctx)
	if err != nil {
		return err
	}
	size, err := remainingSize(src)
	if err != nil {
		return err
	}
	input := &obs.PutObjectInput{Body: src}
	input.Bucket, input.Key, input.ContentLength = s.name, key, size
	if create {
		v, err := c.GetBucketVersioning(s.name)
		if err != nil {
			return obsError(ctx, err, false)
		}
		// OBS validates the XML element but does not fill the embedded XMLName.
		// Reject empty responses, which the SDK would otherwise decode as disabled.
		if v == nil || v.StatusCode != http.StatusOK || v.Status != "" || len(v.ResponseHeaders[obs.HEADER_CONTENT_LENGTH]) == 0 || v.ResponseHeaders[obs.HEADER_CONTENT_LENGTH][0] == "0" {
			return errors.New("conditional writes require unversioned Huawei OBS storage")
		}
		_, err = c.PutObject(input, obs.WithCustomHeader("x-obs-forbid-overwrite", "true"))
		return obsError(ctx, err, true)
	}
	_, err = c.PutObject(input)
	return obsError(ctx, err, false)
}
func (s obsBucket) size(ctx context.Context, key string) (int64, error) {
	c, err := s.client(ctx)
	if err != nil {
		return 0, err
	}
	obj, err := c.GetObjectMetadata(&obs.GetObjectMetadataInput{Bucket: s.name, Key: key})
	if err != nil {
		return 0, obsError(ctx, err, false)
	}
	if obj.ContentLength < 0 {
		return 0, errors.New("invalid Huawei OBS size")
	}
	return obj.ContentLength, nil
}
func (s obsBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, 0, err
	}
	obj, err := c.GetObject(&obs.GetObjectInput{GetObjectMetadataInput: obs.GetObjectMetadataInput{Bucket: s.name, Key: key}})
	if err != nil {
		return nil, 0, obsError(ctx, err, false)
	}
	return obj.Body, obj.ContentLength, nil
}
func (s obsBucket) remove(ctx context.Context, key string) error {
	c, err := s.client(ctx)
	if err != nil {
		return err
	}
	_, err = c.DeleteObject(&obs.DeleteObjectInput{Bucket: s.name, Key: key})
	return obsError(ctx, err, false)
}
func (s obsBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	c, err := s.client(ctx)
	if err != nil {
		return err
	}
	args := &obs.ListObjectsInput{Bucket: s.name}
	args.Prefix, args.MaxKeys = prefix, 100
	if !recursive {
		args.Delimiter = "/"
	}
	for {
		page, err := c.ListObjects(args)
		if err != nil {
			return obsError(ctx, err, false)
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
