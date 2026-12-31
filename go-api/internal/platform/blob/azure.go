package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	azureblob "github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
)

type azureBucket struct{ client *container.Client }

func openAzure() (Store, error) {
	account, secret := os.Getenv("AZURE_BLOB_ACCOUNT_NAME"), os.Getenv("AZURE_BLOB_ACCOUNT_KEY")
	name := os.Getenv("AZURE_BLOB_CONTAINER_NAME")
	u, err := url.Parse(os.Getenv("AZURE_BLOB_ACCOUNT_URL"))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")) || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") || secret == "" {
		return nil, errors.New("invalid Azure Blob storage settings")
	}
	endpoint := u.JoinPath(name).String()
	var client *container.Client
	if secret == "managedidentity" {
		cred, e := azidentity.NewDefaultAzureCredential(nil)
		if e != nil {
			return nil, errors.New("Azure Blob identity unavailable")
		}
		client, err = container.NewClient(endpoint, cred, nil)
	} else {
		cred, e := container.NewSharedKeyCredential(account, secret)
		if e != nil || account == "" {
			return nil, errors.New("invalid Azure Blob account credentials")
		}
		client, err = container.NewClientWithSharedKeyCredential(endpoint, cred, nil)
	}
	if err != nil {
		return nil, errors.New("invalid Azure Blob endpoint")
	}
	return bucketStore{"azure-blob", azureBucket{client}}, nil
}

func azureError(err error) error {
	if err == nil {
		return nil
	}
	if bloberror.HasCode(err, bloberror.BlobNotFound) {
		return fs.ErrNotExist
	}
	var response *azcore.ResponseError
	if errors.As(err, &response) && (response.StatusCode == 401 || response.StatusCode == 403) {
		return fs.ErrPermission
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.New("Azure Blob operation failed")
}

func (s azureBucket) put(ctx context.Context, key string, source io.ReadSeeker, create bool) error {
	options := &blockblob.UploadOptions{}
	if create {
		anyETag := azcore.ETagAny
		options.AccessConditions = &azureblob.AccessConditions{ModifiedAccessConditions: &azureblob.ModifiedAccessConditions{IfNoneMatch: &anyETag}}
	}
	_, err := s.client.NewBlockBlobClient(key).Upload(ctx, streaming.NopCloser(source), options)
	if create && bloberror.HasCode(err, bloberror.BlobAlreadyExists, bloberror.ConditionNotMet) {
		return fs.ErrExist
	}
	return azureError(err)
}
func (s azureBucket) size(ctx context.Context, key string) (int64, error) {
	info, err := s.client.NewBlockBlobClient(key).GetProperties(ctx, nil)
	if err != nil {
		return 0, azureError(err)
	}
	if info.ContentLength == nil || *info.ContentLength < 0 {
		return 0, errors.New("missing Azure Blob size")
	}
	return *info.ContentLength, nil
}
func (s azureBucket) stream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	obj, err := s.client.NewBlockBlobClient(key).DownloadStream(ctx, nil)
	if err != nil {
		return nil, 0, azureError(err)
	}
	size := int64(-1)
	if obj.ContentLength != nil {
		size = *obj.ContentLength
	}
	return obj.Body, size, nil
}
func (s azureBucket) remove(ctx context.Context, key string) error {
	_, err := s.client.NewBlockBlobClient(key).Delete(ctx, nil)
	return azureError(err)
}
func (s azureBucket) list(ctx context.Context, prefix string, recursive bool, visit func([]string) error) error {
	delimiter := "/"
	if recursive {
		delimiter = ""
	}
	limit := int32(100)
	pager := s.client.NewListBlobsHierarchyPager(delimiter, &container.ListBlobsHierarchyOptions{Prefix: &prefix, MaxResults: &limit})
	markers := map[string]bool{}
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return azureError(err)
		}
		if page.Segment == nil || recursive && len(page.Segment.BlobPrefixes) != 0 {
			return ErrKey
		}
		if m := page.NextMarker; m != nil && *m != "" {
			if markers[*m] {
				return ErrKey
			}
			markers[*m] = true
		}
		names := make([]string, 0, len(page.Segment.BlobItems))
		for _, item := range page.Segment.BlobItems {
			if item == nil || item.Name == nil {
				return ErrKey
			}
			names = append(names, *item.Name)
		}
		if err = visit(names); err != nil {
			return err
		}
	}
	return ctx.Err()
}
