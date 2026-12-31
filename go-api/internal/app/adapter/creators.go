package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

type Creators struct {
	client *http.Client
	base   string
}

func NewCreators(endpoint string) *Creators {
	client := outbound.NewRequestClient(outbound.Timeouts{Total: 30 * time.Second, Connect: 5 * time.Second, Read: 30 * time.Second, Write: 30 * time.Second})
	// An exported workspace archive is intended only for the configured host.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Creators{client: client, base: strings.TrimRight(endpoint, "/")}
}

func (c *Creators) Upload(ctx context.Context, filename string, archive io.Reader, size int64) (string, error) {
	target, err := url.Parse(c.base)
	if err != nil || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || target.Scheme != "https" && target.Scheme != "http" {
		return "", errors.New("invalid creators endpoint")
	}
	// Stream the package once between multipart headers with a known length.
	var framing bytes.Buffer
	form := multipart.NewWriter(&framing)
	headers := textproto.MIMEHeader{}
	headers.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": filename}))
	headers.Set("Content-Type", "application/octet-stream")
	if _, err = form.CreatePart(headers); err != nil {
		return "", err
	}
	start := framing.Len()
	if err = form.Close(); err != nil {
		return "", err
	}
	data := framing.Bytes()
	body := io.MultiReader(bytes.NewReader(data[:start]), archive, bytes.NewReader(data[start:]))
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+"/api/v1/templates/anonymous-upload", body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.ContentLength = int64(len(data)) + size
	res, err := c.client.Do(req)
	if err != nil {
		return "", errors.New("creators upload unavailable")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", errors.New("creators upload rejected")
	}
	const max = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return "", err
	}
	var reply struct {
		Data struct {
			Claim string `json:"claim_code"`
		} `json:"data"`
	}
	if len(raw) > max || json.Unmarshal(raw, &reply) != nil || reply.Data.Claim == "" {
		return "", domain.Invalid("Creators Platform did not return a valid claim_code")
	}
	return reply.Data.Claim, nil
}

func (c *Creators) RedirectURL(claim, code string) string {
	q := url.Values{"dsl_claim_code": {claim}}
	if code != "" {
		q.Set("oauth_code", code)
	}
	return c.base + "?" + q.Encode()
}
