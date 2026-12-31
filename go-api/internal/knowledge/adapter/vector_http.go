package adapter

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var errNoCollection = errors.New("collection does not exist")
var errCollectionExists = errors.New("collection exists")
var collectionName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,254}$`)

type vectorHTTP struct {
	client                http.Client
	sign                  func(*http.Request, []byte) error
	retries               int
	retryTimeout          bool
	endpoint, header, key string
	retryHosts            []string
}

// Deployment endpoints can be private. Keep credentials on the configured
// origin and never propagate upstream response bodies as application errors.
func newVectorHTTP(endpoint domain.VectorEndpoint, header string, timeout time.Duration) (vectorHTTP, error) {
	u, err := url.Parse(endpoint.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return vectorHTTP{}, domain.ErrVectorRoute
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	client := http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return vectorHTTP{client: client, endpoint: strings.TrimRight(u.String(), "/"), header: header, key: endpoint.Key}, nil
}

func (c vectorHTTP) request(ctx context.Context, method, path string, body, out any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return domain.ErrVectorStore
		}
	}
	return c.send(ctx, method, path, "application/json", data, out)
}

func (c vectorHTTP) send(ctx context.Context, method, path, contentType string, data []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, bytes.NewReader(data))
	if err != nil {
		return domain.ErrVectorRoute
	}
	req.Header.Set("Content-Type", contentType)
	if c.key != "" {
		req.Header.Set(c.header, c.key)
	}
	if c.sign != nil {
		if err = c.sign(req, data); err != nil {
			return domain.ErrVectorStore
		}
	}
	var res *http.Response
	for attempt := 0; ; attempt++ {
		if attempt != 0 && req.GetBody != nil {
			req = req.Clone(ctx)
			if len(c.retryHosts) > 0 {
				host := c.retryHosts[attempt%len(c.retryHosts)]
				req.Host = host
				req.URL.Host = host
			}
			req.Body, err = req.GetBody()
			if err != nil {
				return domain.ErrVectorStore
			}
		}
		res, err = c.client.Do(req)
		if attempt >= c.retries || ctx.Err() != nil {
			break
		}
		if err != nil {
			var e net.Error
			if errors.As(err, &e) && e.Timeout() && !c.retryTimeout {
				break
			}
			continue
		}
		if res.StatusCode != 429 && res.StatusCode != 502 && res.StatusCode != 503 && res.StatusCode != 504 {
			break
		}
		_ = res.Body.Close()
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return domain.ErrVectorStore
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusNotFound:
		return errNoCollection
	case http.StatusConflict:
		return errCollectionExists
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return domain.ErrVectorStore
	}
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit {
		return domain.ErrVectorStore
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return domain.ErrVectorStore
	}
	return nil
}

func (c *vectorHTTP) configureTLS(ca, serverName string) error {
	if !strings.HasPrefix(c.endpoint, "https://") || ca == "" && serverName == "" {
		return nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: serverName}
	if ca != "" {
		pem, err := os.ReadFile(ca)
		cfg.RootCAs = x509.NewCertPool()
		if err != nil || !cfg.RootCAs.AppendCertsFromPEM(pem) {
			return domain.ErrVectorRoute
		}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = cfg
	c.client.Transport = tr
	return nil
}

func vectorPointIDs(dataset string, points []domain.Point) ([]string, error) {
	ids := make([]string, len(points))
	seen := make(map[string]bool, len(points))
	for i, p := range points {
		if len(p.Vector) == 0 || len(p.Vector) != len(points[0].Vector) || p.Document == "" || p.Dataset != dataset || p.Node == "" || seen[p.Node] {
			return nil, domain.ErrEmbedding
		}
		seen[p.Node] = true
		ids[i] = p.Node
	}
	return ids, nil
}
