package blob

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type cloud struct {
	client               *s3.Client
	kind, bucket, prefix string
}

// Open selects the same key namespace as the existing Dify storage backend.
// Storage endpoints are deployment configuration, never graph/request input.
func Open(ctx context.Context, root string) (Store, error) {
	return openKind(ctx, cmp.Or(os.Getenv("STORAGE_TYPE"), "opendal"), root)
}

func openKind(ctx context.Context, kind, root string) (Store, error) {
	switch kind {
	case "supabase":
		return openSupabase(ctx)
	case "clickzetta-volume":
		return openClickVolume()
	case "huawei-obs":
		return openOBS(ctx)
	case "tencent-cos":
		return openCOS()
	case "baidu-obs":
		return openBOS()
	case "volcengine-tos":
		return openTOS()
	case "aliyun-oss":
		return openAliyun()
	case "oci-storage":
		// 1.21.1 uses Oracle's S3 compatibility endpoint with path addressing.
		cfg := s3Config{kind: kind, bucket: os.Getenv("OCI_BUCKET_NAME"), region: os.Getenv("OCI_REGION"), endpoint: os.Getenv("OCI_ENDPOINT"), id: os.Getenv("OCI_ACCESS_KEY"), secret: os.Getenv("OCI_SECRET_KEY"), style: "path"}
		if cfg.endpoint == "" || cfg.id == "" || cfg.secret == "" {
			return nil, errors.New("missing OCI storage endpoint or credentials")
		}
		return cfg.open(ctx)
	case "google-storage":
		return openGoogle(ctx)
	case "azure-blob":
		return openAzure()
	}
	scheme := cmp.Or(os.Getenv("OPENDAL_SCHEME"), "fs")
	if kind == "local" || kind == "opendal" && scheme == "fs" {
		if kind == "local" {
			root = cmp.Or(os.Getenv("STORAGE_LOCAL_PATH"), root)
		}
		return Local{Root: root, StorageType: kind}, nil
	}
	if kind != "s3" && (kind != "opendal" || scheme != "s3") {
		return nil, errors.New("unsupported storage backend")
	}
	bucket, region, endpoint := os.Getenv("S3_BUCKET_NAME"), os.Getenv("S3_REGION"), os.Getenv("S3_ENDPOINT")
	id, secret := os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY")
	managed, _ := strconv.ParseBool(os.Getenv("S3_USE_AWS_MANAGED_IAM"))
	style := os.Getenv("S3_ADDRESS_STYLE")
	prefix := ""
	if kind == "opendal" {
		bucket, region, endpoint = os.Getenv("OPENDAL_S3_BUCKET"), os.Getenv("OPENDAL_S3_REGION"), os.Getenv("OPENDAL_S3_ENDPOINT")
		id, secret = os.Getenv("OPENDAL_S3_ACCESS_KEY_ID"), os.Getenv("OPENDAL_S3_SECRET_ACCESS_KEY")
		prefix = strings.Trim(os.Getenv("OPENDAL_S3_ROOT"), "/")
		if prefix != "" {
			prefix += "/"
		}
		virtual, _ := strconv.ParseBool(os.Getenv("OPENDAL_S3_ENABLE_VIRTUAL_HOST_STYLE"))
		if virtual {
			style = "virtual"
		} else {
			style = "path"
		}
		managed = false
	}
	if managed {
		id, secret = "", ""
	}
	return (s3Config{kind: kind, bucket: bucket, region: region, endpoint: endpoint, id: id, secret: secret, style: style, prefix: prefix}).open(ctx)
}

type s3Config struct {
	kind, bucket, region, endpoint, id, secret, style, prefix string
}

func (s s3Config) open(ctx context.Context) (SignedStore, error) {
	bucket, region, endpoint, id, secret := s.bucket, s.region, s.endpoint, s.id, s.secret
	if bucket == "" {
		return nil, errors.New("S3 bucket is required")
	}
	options := []func(*config.LoadOptions) error{}
	if region != "" {
		options = append(options, config.WithRegion(region))
	}
	if id != "" || secret != "" {
		if id == "" || secret == "" {
			return nil, errors.New("incomplete S3 credentials")
		}
		options = append(options, config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(id, secret, "")))
	}
	cfg, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
		o.UsePathStyle = s.style == "path" || s.style != "virtual" && endpoint != ""
	})
	return &cloud{client: client, kind: s.kind, bucket: bucket, prefix: s.prefix}, nil
}

func (s *cloud) Kind() string { return s.kind }
func (s *cloud) Create(ctx context.Context, key string, data []byte) error {
	return s.CreateFrom(ctx, key, bytes.NewReader(data))
}
func (s *cloud) CreateFrom(ctx context.Context, key string, source io.ReadSeeker) error {
	return s.put(ctx, key, source, aws.String("*"))
}
func (s *cloud) Replace(ctx context.Context, key string, data []byte) error {
	return s.ReplaceFrom(ctx, key, bytes.NewReader(data))
}
func (s *cloud) ReplaceFrom(ctx context.Context, key string, body io.ReadSeeker) error {
	return s.put(ctx, key, body, nil)
}

func (s *cloud) put(ctx context.Context, key string, data io.ReadSeeker, condition *string) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key), Body: data, IfNoneMatch: condition})
	var response interface{ HTTPStatusCode() int }
	if condition != nil && errors.As(err, &response) && response.HTTPStatusCode() == 412 {
		return errors.Join(fs.ErrExist, err)
	}
	return err
}
func (s *cloud) Read(ctx context.Context, key string, limit int64) ([]byte, error) {
	return readBounded(ctx, s, key, limit)
}

func objectError(err error) error {
	var response interface{ HTTPStatusCode() int }
	if errors.As(err, &response) {
		switch response.HTTPStatusCode() {
		case 404:
			return errors.Join(fs.ErrNotExist, err)
		case 403:
			return errors.Join(fs.ErrPermission, err)
		}
	}
	return err
}

func (s *cloud) Size(ctx context.Context, key string) (int64, error) {
	if err := validate(ctx, key); err != nil {
		return 0, err
	}
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key)})
	if err != nil {
		return 0, objectError(err)
	}
	if out.ContentLength == nil || *out.ContentLength < 0 {
		return 0, errors.New("missing S3 object size")
	}
	return *out.ContentLength, nil
}

func (s *cloud) Stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	if err := validate(ctx, key); err != nil {
		return nil, 0, err
	}
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key)})
	if err != nil {
		return nil, 0, objectError(err)
	}
	size := int64(-1)
	if out.ContentLength != nil {
		size = *out.ContentLength
	}
	return out.Body, size, nil
}

func (s *cloud) Remove(ctx context.Context, key string) error {
	if err := validate(ctx, key); err != nil {
		return err
	}
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key)})
	return err
}

func (s *cloud) Visit(ctx context.Context, dir string, visit func([]string) error) error {
	return s.list(ctx, dir, false, visit)
}

func (s *cloud) ListTree(ctx context.Context, dir string) ([]string, error) {
	var keys []string
	err := s.list(ctx, dir, true, func(batch []string) error {
		keys = append(keys, batch...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func (s *cloud) list(ctx context.Context, dir string, recursive bool, visit func([]string) error) error {
	if err := validate(ctx, dir); err != nil {
		return err
	}
	prefix := s.prefix + dir + "/"
	var delimiter *string
	if !recursive {
		delimiter = aws.String("/")
	}
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: &s.bucket, Prefix: &prefix, Delimiter: delimiter, MaxKeys: aws.Int32(100)}, func(o *s3.ListObjectsV2PaginatorOptions) { o.StopOnDuplicateToken = true })
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		if recursive && (len(page.CommonPrefixes) > 0 || aws.ToBool(page.IsTruncated) && !pages.HasMorePages()) {
			return ErrKey
		}
		var names []string
		for _, item := range page.Contents {
			name, ok := strings.CutPrefix(aws.ToString(item.Key), prefix)
			if recursive {
				if !ok || validate(ctx, name) != nil {
					return ErrKey
				}
				names = append(names, dir+"/"+name)
			} else if ok && !strings.Contains(name, "/") && validate(ctx, name) == nil {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			if err := visit(names); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
