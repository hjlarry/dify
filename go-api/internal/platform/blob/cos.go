package blob

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	cos "github.com/tencentyun/cos-go-sdk-v5"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type cosBucket struct{ client *cos.Client }

func openCOS() (Store, error) {
	name := os.Getenv("TENCENT_COS_BUCKET_NAME")
	id, secret := os.Getenv("TENCENT_COS_SECRET_ID"), os.Getenv("TENCENT_COS_SECRET_KEY")
	scheme := cmp.Or(os.Getenv("TENCENT_COS_SCHEME"), "https")
	if name == "" || id == "" || secret == "" || scheme != "http" && scheme != "https" {
		return nil, errors.New("invalid Tencent COS settings")
	}
	var u *url.URL
	var err error
	if domain := os.Getenv("TENCENT_COS_CUSTOM_DOMAIN"); domain != "" {
		u, err = url.Parse(scheme + "://" + strings.TrimSuffix(domain, "/"))
	} else {
		u, err = cos.NewBucketURL(name, os.Getenv("TENCENT_COS_REGION"), scheme == "https")
	}
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("invalid Tencent COS endpoint")
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: u}, &http.Client{Timeout: 3 * time.Minute, Transport: &cos.AuthorizationTransport{SecretID: id, SecretKey: secret}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
	return bucketStore{"tencent-cos", cosBucket{client}}, nil
}
func cosError(err error, create bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var e *cos.ErrorResponse
	if errors.As(err, &e) && e.Response != nil {
		switch {
		case create && e.Code == "FileAlreadyExists":
			return fs.ErrExist
		case e.Code == "NoSuchKey" || e.Response.StatusCode == 404 && e.Code == "":
			return fs.ErrNotExist
		case e.Response.StatusCode == 401 || e.Response.StatusCode == 403:
			return fs.ErrPermission
		}
	}
	return errtext.New("Tencent COS operation failed")
}

func (s cosBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	size, err := remainingSize(src)
	if err != nil {
		return err
	}
	opt := &cos.ObjectPutHeaderOptions{ContentLength: size}
	if create {
		// Forbid-overwrite cannot protect private keys in versioned buckets.
		version, _, err := s.client.Bucket.GetVersioning(ctx)
		if err != nil {
			return cosError(err, false)
		}
		if version == nil || version.XMLName.Local != "VersioningConfiguration" || version.Status != "" {
			return errors.New("conditional writes require unversioned Tencent COS storage")
		}
		h := make(http.Header)
		h.Set("x-cos-forbid-overwrite", "true")
		opt.XOptionHeader = &h
	}
	_, err = s.client.Object.Put(ctx, key, src, &cos.ObjectPutOptions{ObjectPutHeaderOptions: opt})
	return cosError(err, create)
}
func (s cosBucket) size(ctx context.Context, key string) (int64, error) {
	res, err := s.client.Object.Head(ctx, key, nil)
	if err != nil {
		return 0, cosError(err, false)
	}
	if res.ContentLength < 0 {
		return 0, errors.New("invalid Tencent COS object size")
	}
	return res.ContentLength, nil
}
func (s cosBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	res, err := s.client.Object.Get(ctx, key, nil)
	if err != nil {
		return nil, 0, cosError(err, false)
	}
	return res.Body, res.ContentLength, nil
}
func (s cosBucket) remove(ctx context.Context, key string) error {
	_, err := s.client.Object.Delete(ctx, key)
	return cosError(err, false)
}
func (s cosBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	args := &cos.BucketGetOptions{Prefix: prefix, MaxKeys: 100}
	if !recursive {
		args.Delimiter = "/"
	}
	for {
		page, _, err := s.client.Bucket.Get(ctx, args)
		if err != nil {
			return cosError(err, false)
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
