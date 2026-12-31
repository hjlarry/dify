package document

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// NewExtractor uses only a deployment-managed endpoint. Never send uploaded
// documents or credentials to the public Unstructured API by default.
func NewExtractor(endpoint, key string, timeout time.Duration) (Extractor, error) {
	if endpoint == "" {
		return Extractor{}, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return Extractor{}, errors.New("invalid unstructured endpoint")
	}
	if timeout == 0 {
		timeout = 300 * time.Second
	}
	if timeout < 0 || timeout > time.Hour {
		return Extractor{}, errors.New("invalid unstructured timeout")
	}
	suffix := "/general/v0/general"
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), suffix) + suffix
	u.RawPath = ""
	client := &http.Client{
		Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: time.Minute, MaxResponseHeaderBytes: 1 << 20},
	}
	return Extractor{Partition: func(ctx context.Context, ext string, data []byte) (string, error) {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("files", "upload"+ext)
		if err != nil {
			return "", ErrInvalid
		}
		if _, err := file.Write(data); err != nil {
			return "", ErrInvalid
		}
		if err := form.Close(); err != nil {
			return "", ErrInvalid
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &body)
		if err != nil {
			return "", ErrInvalid
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Accept", "application/json")
		if key != "" {
			req.Header.Set("unstructured-api-key", key)
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", errors.New("unstructured service unavailable")
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return "", ErrInvalid
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxOutput+1))
		if err != nil {
			return "", ErrInvalid
		}
		if len(b) > maxOutput {
			return "", ErrSize
		}
		var elements []struct{ Text string }
		if json.Unmarshal(b, &elements) != nil || elements == nil {
			return "", ErrInvalid
		}
		var text strings.Builder
		for i, element := range elements {
			if i > 0 {
				text.WriteByte('\n')
			}
			text.WriteString(element.Text)
		}
		return text.String(), nil
	}}, nil
}
