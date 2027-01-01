package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

type ExternalGateway struct{ Client *http.Client }

func NewExternalGateway(limits config.ExternalLimits) *ExternalGateway {
	c := outbound.NewRequestClient(outbound.Timeouts{
		Connect: time.Duration(limits.Connect) * time.Second, Total: time.Duration(limits.Timeout) * time.Second,
	})
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &ExternalGateway{Client: c}
}

func failure(reason, detail string) *domain.ExternalVerificationError {
	return &domain.ExternalVerificationError{Reason: reason, Subreason: detail}
}

func externalEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		strings.ContainsAny(raw, "?#\\") || strings.Contains(u.Hostname(), "%") || strings.IndexFunc(raw, func(r rune) bool { return r <= 32 || r == 127 }) >= 0 {
		return nil, failure("connection_failed", "invalid_a2a_endpoint")
	}
	if u.Port() != "" {
		n, err := strconv.Atoi(u.Port())
		if err != nil || n < 1 || n > 65535 {
			return nil, failure("connection_failed", "invalid_a2a_endpoint")
		}
	}
	return u, nil
}

func externalOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func checkedInterface(endpoint, remote string) error {
	a, err := externalEndpoint(endpoint)
	if err != nil {
		return err
	}
	b, err := externalEndpoint(remote)
	if err != nil {
		return err
	}
	if externalOrigin(a) != externalOrigin(b) {
		return failure("connection_failed", "invalid_a2a_endpoint")
	}
	return nil
}

func operationURL(raw, tenant, op string) string {
	if tenant != "" {
		op = url.PathEscape(tenant) + "/" + op
	}
	return strings.TrimRight(raw, "/") + "/" + op
}

func (g *ExternalGateway) request(ctx context.Context, method, location, token string, ext, stream bool, body []byte) (*http.Response, error) {
	if _, err := externalEndpoint(location); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, location, bytes.NewReader(body))
	if err != nil {
		return nil, failure("connection_failed", "invalid_a2a_endpoint")
	}
	req.Header.Set("Accept", "application/a2a+json")
	req.Header.Set("A2A-Version", "1.0")
	req.Header.Set("Accept-Encoding", "identity")
	if body != nil {
		req.Header.Set("Content-Type", "application/a2a+json")
	}
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	if ext {
		req.Header.Set("A2A-Extensions", domain.TraceabilityURI)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return g.Client.Do(req)
}

func externalBody(r *http.Response, limit int64) ([]byte, error) {
	media := domain.ExternalMediaType(r.Header.Get("Content-Type"))
	enc := strings.ToLower(r.Header.Get("Content-Encoding"))
	if enc != "" && enc != "identity" || media != "application/json" && media != "application/a2a+json" || r.ContentLength > limit {
		return nil, domain.ErrExternalInput
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, domain.ErrExternalInput
	}
	return data, nil
}

// Reject duplicate members before interpreting a remote response. Decoding
// into a map with json.Unmarshal alone would keep the last value silently.
func strictObject(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, domain.ErrExternalInput
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parse func(int) (any, error)
	parse = func(depth int) (any, error) {
		if depth > 128 {
			return nil, domain.ErrExternalInput
		}
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if n, ok := token.(json.Number); ok {
			if _, err := n.Float64(); err != nil {
				return nil, domain.ErrExternalInput
			}
		}
		switch token {
		case json.Delim('{'):
			result := map[string]any{}
			for dec.More() {
				t, err := dec.Token()
				key, ok := t.(string)
				if err != nil || !ok {
					return nil, domain.ErrExternalInput
				}
				if _, duplicate := result[key]; duplicate {
					return nil, domain.ErrExternalAmbiguous
				}
				value, err := parse(depth + 1)
				if err != nil {
					return nil, err
				}
				result[key] = value
			}
			_, err = dec.Token()
			return result, err
		case json.Delim('['):
			result := []any{}
			for dec.More() {
				value, err := parse(depth + 1)
				if err != nil {
					return nil, err
				}
				result = append(result, value)
			}
			_, err = dec.Token()
			return result, err
		default:
			return token, nil
		}
	}
	value, err := parse(0)
	if errors.Is(err, domain.ErrExternalAmbiguous) {
		return nil, err
	}
	obj, ok := value.(map[string]any)
	if err != nil || !ok {
		return nil, domain.ErrExternalInput
	}
	if _, err = dec.Token(); !errors.Is(err, io.EOF) {
		return nil, domain.ErrExternalInput
	}
	return obj, nil
}
