package adapter

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

// RemoteFiles uses the same restricted HTTP transport for metadata, upload
// and every redirect. Only the response headers are needed for probing.
type RemoteFiles struct{ client *http.Client }

func NewRemoteFiles() RemoteFiles { return RemoteFiles{client: outbound.NewClient(30 * time.Second)} }

var invalidRemote = identity.Reject(502, "remote_file_invalid_response", "The remote file server returned an invalid response.")
var unavailableRemote = identity.Reject(502, "remote_file_unavailable", "The remote file is temporarily unavailable.")

func remoteRequest(ctx context.Context, uri, method string) *http.Request {
	req, err := http.NewRequestWithContext(ctx, method, uri, nil)
	if err != nil || req.URL.User != nil || req.URL.Hostname() == "" || req.URL.Port() == "0" || req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil
	}
	req.Header.Set("Accept-Encoding", "identity")
	return req
}

func (f RemoteFiles) request(ctx context.Context, uri, method string) (*http.Response, error) {
	req := remoteRequest(ctx, uri, method)
	if req == nil {
		return nil, identity.Reject(400, "remote_file_invalid_url", "The remote file URL is invalid.")
	}
	resp, err := f.client.Do(req)
	if errors.Is(err, outbound.ErrDestination) {
		return nil, identity.Reject(400, "remote_file_url_blocked", "The remote file URL is not allowed.")
	}
	if err != nil {
		return nil, unavailableRemote
	}
	if resp.StatusCode == 200 {
		return resp, nil
	}
	_ = resp.Body.Close()
	if method == http.MethodHead {
		return f.request(ctx, uri, http.MethodGet)
	}
	switch resp.StatusCode {
	case 401, 403:
		return nil, identity.Reject(400, "remote_file_access_denied", "The remote file cannot be accessed without authorization.")
	case 404, 410:
		return nil, identity.Reject(404, "remote_file_not_found", "The remote file could not be found.")
	default:
		return nil, unavailableRemote
	}
}

func (f RemoteFiles) Info(ctx context.Context, uri string) (domain.Object, error) {
	r, err := f.request(ctx, uri, http.MethodHead)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Body.Close() }()
	media := r.Header.Get("Content-Type")
	if media == "" {
		media = "application/octet-stream"
	}
	length := r.ContentLength
	if r.Header.Get("Content-Length") == "" {
		length = -1
	}
	return domain.Object{"file_type": media, "file_length": length}, nil
}

func (f RemoteFiles) Fetch(ctx context.Context, uri string, limits domain.UploadLimits) (domain.FileInput, error) {
	return f.fetch(ctx, uri, limits, false)
}

func (f RemoteFiles) FetchDeployment(ctx context.Context, uri string, limits domain.UploadLimits) (domain.FileInput, error) {
	bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return f.fetch(bounded, uri, limits, true)
}

func (f RemoteFiles) fetch(ctx context.Context, uri string, limits domain.UploadLimits, deployment bool) (domain.FileInput, error) {
	var in domain.FileInput
	var limit int64
	resp, err := f.request(ctx, uri, http.MethodHead)
	if err != nil {
		return in, err
	}
	if deployment {
		in, limit, err = deploymentMetadata(resp, limits)
		if err != nil {
			_ = resp.Body.Close()
			return in, err
		}
	}
	if resp.Request.Method == http.MethodHead {
		_ = resp.Body.Close()
		if !deployment {
			if _, _, err = remoteMetadata(resp, limits); err != nil {
				return in, err
			}
		}
		if resp, err = f.request(ctx, uri, http.MethodGet); err != nil {
			return in, err
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return in, invalidRemote
	}
	if !deployment {
		in, limit, err = remoteMetadata(resp, limits)
		if err != nil {
			return domain.FileInput{}, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return domain.FileInput{}, unavailableRemote
	}
	if int64(len(data)) > limit {
		return domain.FileInput{}, domain.ErrTooLarge
	}
	if in.Media == "" {
		in.Media = http.DetectContentType(data)
	}
	in.Data, in.Source = data, uri
	return in, nil
}
func remoteMetadata(resp *http.Response, limits domain.UploadLimits) (domain.FileInput, int64, error) {
	_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	name := params["filename"]
	if strings.ContainsAny(name, "/\\") {
		return domain.FileInput{}, 0, invalidRemote
	}
	if name == "" {
		name = path.Base(resp.Request.URL.Path)
	}
	if name == "." || name == "/" || name == "" {
		name = "file"
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if path.Ext(name) == "" {
		if exts, _ := mime.ExtensionsByType(media); len(exts) > 0 {
			name += exts[0]
		}
	}
	limit := int64(limits.SizeLimit(domain.FileKind(strings.TrimPrefix(path.Ext(name), ".")))) << 20
	if resp.ContentLength > limit {
		return domain.FileInput{}, 0, domain.ErrTooLarge
	}
	return domain.FileInput{Name: name, Media: media}, limit, nil
}

// Deployment uploads keep metadata from the successful probe. The URL
// basename takes precedence over both Content-Disposition and Content-Type.
func deploymentMetadata(resp *http.Response, limits domain.UploadLimits) (domain.FileInput, int64, error) {
	urlPath := resp.Request.URL.Path
	name := urlPath[strings.LastIndexByte(urlPath, '/')+1:]
	if name == "" {
		_, params, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
		name = params["filename"]
		if name == "" {
			name = strings.ReplaceAll(uuid.NewString(), "-", "")
		}
	}
	if strings.ContainsAny(name, "/\\") {
		return domain.FileInput{}, 0, invalidRemote
	}
	suffix := strings.ToLower(path.Ext(name))
	media, _, _ := strings.Cut(mime.TypeByExtension(suffix), ";")
	if media == "" {
		media, _, _ = mime.ParseMediaType(resp.Header.Get("Content-Type"))
	}
	if media == "" {
		media = "application/octet-stream"
	}
	limit := int64(limits.SizeLimit(domain.FileKind(strings.TrimPrefix(suffix, ".")))) << 20
	if resp.ContentLength > limit {
		return domain.FileInput{}, 0, domain.ErrTooLarge
	}
	return domain.FileInput{Name: name, Media: media}, limit, nil
}
