package blob

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"strings"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/storage/v1"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

type googleBucket struct {
	client *storage.Service
	name   string
}

func openGoogle(ctx context.Context) (Store, error) {
	name := os.Getenv("GOOGLE_STORAGE_BUCKET_NAME")
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return nil, errors.New("invalid Google Storage bucket")
	}
	opts := []option.ClientOption{option.WithScopes(storage.DevstorageReadWriteScope), option.WithTelemetryDisabled()}
	account := os.Getenv("GOOGLE_STORAGE_SERVICE_ACCOUNT_JSON_BASE64")
	if emulator := os.Getenv("STORAGE_EMULATOR_HOST"); emulator != "" {
		u, err := url.Parse(emulator)
		if err != nil || !loopbackHTTP(u) || account != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
			return nil, errors.New("invalid Google Storage emulator settings")
		}
		opts = append(opts, option.WithoutAuthentication(), option.WithEndpoint(u.JoinPath("storage/v1/").String()))
	} else if account != "" {
		data, err := base64.StdEncoding.DecodeString(account)
		if err != nil {
			return nil, errors.New("invalid Google Storage service account")
		}
		opts = append(opts, option.WithAuthCredentialsJSON(option.ServiceAccount, data))
	}
	client, err := storage.NewService(ctx, opts...)
	if err != nil {
		return nil, errtext.New("Google Storage client unavailable")
	}
	return bucketStore{"google-storage", googleBucket{client, name}}, nil
}

func googleError(err error, create bool) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var response *googleapi.Error
	if errors.As(err, &response) {
		switch response.Code {
		case 404:
			return fs.ErrNotExist
		case 401, 403:
			return fs.ErrPermission
		case 412:
			if create {
				return fs.ErrExist
			}
		}
	}
	return errtext.New("Google Storage operation failed")
}

func (s googleBucket) put(ctx context.Context, key string, src io.ReadSeeker, create bool) error {
	request := s.client.Objects.Insert(s.name, &storage.Object{Name: key}).Media(checkedReader{ctx, src}, googleapi.ContentType("application/octet-stream"), googleapi.ChunkSize(8<<20))
	if create {
		request.IfGenerationMatch(0)
	}
	_, err := request.Context(ctx).Do()
	return googleError(err, create)
}
func (s googleBucket) size(ctx context.Context, key string) (int64, error) {
	obj, err := s.client.Objects.Get(s.name, key).Context(ctx).Do()
	if err != nil {
		return 0, googleError(err, false)
	}
	if obj.Name != key || int64(obj.Size) < 0 {
		return 0, errors.New("invalid Google Storage object")
	}
	return int64(obj.Size), nil
}
func (s googleBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	response, err := s.client.Objects.Get(s.name, key).Context(ctx).Download()
	if err != nil {
		return nil, 0, googleError(err, false)
	}
	return response.Body, response.ContentLength, nil
}
func (s googleBucket) remove(ctx context.Context, key string) error {
	return googleError(s.client.Objects.Delete(s.name, key).Context(ctx).Do(), false)
}
func (s googleBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	query := s.client.Objects.List(s.name).Prefix(prefix).MaxResults(100).Context(ctx)
	if !recursive {
		query.Delimiter("/")
	}
	seen := map[string]bool{}
	for {
		page, err := query.Do()
		if err != nil {
			return googleError(err, false)
		}
		if recursive && len(page.Prefixes) > 0 || seen[page.NextPageToken] {
			return ErrKey
		}
		names := make([]string, 0, len(page.Items))
		for _, obj := range page.Items {
			if obj == nil {
				return ErrKey
			}
			names = append(names, obj.Name)
		}
		if err = visit(names); err != nil {
			return err
		}
		if page.NextPageToken == "" {
			return ctx.Err()
		}
		seen[page.NextPageToken] = true
		query.PageToken(page.NextPageToken)
	}
}
