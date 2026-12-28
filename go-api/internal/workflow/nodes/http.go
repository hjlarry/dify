package nodes

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// FileAccess is bound by the host to the run's tenant and identity. Store
// writes a tool file and returns an authorized reference for downstream nodes.
type FileAccess interface {
	Load(context.Context, engine.File, int64) ([]byte, error)
	Store(context.Context, string, string, []byte) (engine.File, error)
}

type HTTPOptions struct {
	Files                      FileAccess
	MaxBinarySize, MaxTextSize int64
	Timeouts                   outbound.Timeouts
}

type requestConfig struct {
	Method, URL, Headers, Params string
	Authorization                struct {
		Type   string
		Config *struct {
			Type, Header string
			Key          string `json:"api_key"`
		}
	}
	Timeout struct{ Connect, Read, Write int }
	Body    struct {
		Type string
		Data json.RawMessage
	}
	Strategy string `json:"error_strategy"`
	Retry    struct {
		Enabled bool `json:"retry_enabled"`
	} `json:"retry_config"`
}

func httpError(kind, message string) error { return &engine.NodeError{Type: kind, Message: message} }

func HTTPRequest(options HTTPOptions) engine.Executor {
	return httpRequest(options, outbound.NewRequestClient)
}

func httpRequest(options HTTPOptions, clientFor func(outbound.Timeouts) *http.Client) engine.Executor {
	if options.MaxBinarySize <= 0 {
		options.MaxBinarySize = 10 << 20
	}
	if options.MaxTextSize <= 0 {
		options.MaxTextSize = 1 << 20
	}
	return func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		var cfg requestConfig
		var out = engine.Result{Inputs: engine.Fields{}, Process: engine.Fields{}}
		if err := in.Node.Decode(&cfg); err != nil {
			return out, err
		}
		req, log, err := cfg.request(ctx, in.Variables, options)
		if err != nil {
			return out, err
		}
		out.Process["request"] = log
		client := clientFor(cfg.timeouts(options.Timeouts))
		defer client.CloseIdleConnections()
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if errors.Is(err, outbound.ErrDestination) {
				return out, httpError("InvalidURLError", outbound.ErrDestination.Error())
			}
			// Do not echo the raw URL (possibly containing secret variables).
			unknown := req.Method != "GET" && req.Method != "HEAD" && req.Method != "OPTIONS"
			return out, &engine.NodeError{Type: "HttpRequestNodeError", Message: "HTTP request failed", Uncertain: unknown}
		}
		defer res.Body.Close()
		out.Outputs, err = options.outputs(ctx, req.URL, res)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			return out, err
		}
		out.Order = []string{"status_code", "body", "headers", "files"}
		if (res.StatusCode < 200 || res.StatusCode >= 300) && (cfg.Strategy != "" || cfg.Retry.Enabled) {
			return out, httpError("HTTPResponseCodeError", fmt.Sprintf("Request failed with status code %d", res.StatusCode))
		}
		return out, nil
	}
}

func (c requestConfig) timeouts(t outbound.Timeouts) outbound.Timeouts {
	bound := func(seconds int, limit, def time.Duration) time.Duration {
		if limit <= 0 {
			limit = def
		}
		if seconds > 0 && seconds <= int(limit/time.Second) {
			return time.Duration(seconds) * time.Second
		}
		return limit
	}
	t.Connect = bound(c.Timeout.Connect, t.Connect, 10*time.Second)
	t.Read = bound(c.Timeout.Read, t.Read, 10*time.Minute)
	t.Write = bound(c.Timeout.Write, t.Write, 10*time.Minute)
	if t.Total <= 0 {
		t.Total = t.Connect + t.Read + t.Write
	}
	return t
}

func (c requestConfig) request(ctx context.Context, r engine.Reader, opt HTTPOptions) (*http.Request, string, error) {
	method := strings.ToUpper(c.Method)
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
	default:
		return nil, "", httpError("InvalidHttpMethodError", "invalid HTTP method")
	}
	rendered := r.Render(c.URL)
	u, err := url.Parse(rendered.Text())
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil, "", httpError("InvalidURLError", "url should start with http:// or https://")
	}
	safeURL, err := url.Parse(rendered.Log())
	if err != nil {
		safeURL = &url.URL{Path: "[redacted]"}
	}
	var params, logged []string
	for _, line := range strings.Split(c.Params, "\n") {
		name, value, _ := strings.Cut(line, ":")
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		k, v := r.Render(name), r.Render(strings.TrimSpace(value))
		params = append(params, url.QueryEscape(k.Text())+"="+url.QueryEscape(v.Text()))
		logged = append(logged, url.QueryEscape(k.Log())+"="+url.QueryEscape(v.Log()))
	}
	if len(params) > 0 {
		u.RawQuery = strings.Join(params, "&")
		safeURL.RawQuery = strings.Join(logged, "&")
	}
	payload, media, bodyLog, err := c.payload(ctx, r, opt)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, "", httpError("InvalidURLError", "invalid request URL")
	}
	headers := r.Render(c.Headers)
	req.Header = parseHeaders(headers.Text())
	logHeaders := parseHeaders(headers.Log())
	if err := c.authorize(r, req.Header, logHeaders); err != nil {
		return nil, "", err
	}
	if media != "" && (c.Body.Type == "form-data" || req.Header.Get("Content-Type") == "") {
		req.Header.Set("Content-Type", media)
		logHeaders.Set("Content-Type", media)
	}
	for _, k := range []string{"Authorization", "Cookie", "X-Api-Key", "Proxy-Authorization"} {
		if logHeaders.Get(k) != "" {
			logHeaders.Set(k, "********")
		}
	}
	var log strings.Builder
	fmt.Fprintf(&log, "%s %s HTTP/1.1\r\nHost: %s\r\n", method, safeURL.RequestURI(), safeURL.Host)
	if err := logHeaders.Write(&log); err != nil {
		return nil, "", httpError("HttpRequestNodeError", "Invalid headers")
	}
	if bodyLog != "" {
		log.WriteString("\r\n")
		log.WriteString(bodyLog)
	}
	return req, log.String(), nil
}

func parseHeaders(source string) http.Header {
	h := http.Header{}
	for _, line := range strings.Split(source, "\n") {
		k, v, _ := strings.Cut(line, ":")
		if key := strings.TrimSpace(k); key != "" {
			h.Set(key, strings.TrimSpace(v))
		}
	}
	return h
}

func (c requestConfig) authorize(r engine.Reader, h, log http.Header) error {
	switch c.Authorization.Type {
	case "no-auth", "":
		return nil
	case "api-key":
	default:
		return httpError("AuthorizationConfigError", "unsupported authorization")
	}
	auth := c.Authorization.Config
	if auth == nil {
		return httpError("AuthorizationConfigError", "authorization config is required")
	}
	key := r.Render(auth.Key).Text()
	if key == "" {
		return nil
	}
	name := auth.Header
	if name == "" {
		name = "Authorization"
	}
	switch auth.Type {
	case "basic":
		if strings.Contains(key, ":") {
			key = base64.StdEncoding.EncodeToString([]byte(key))
		}
		key = "Basic " + key
	case "bearer":
		key = "Bearer " + key
	case "custom":
	default:
		return httpError("AuthorizationConfigError", "unsupported API key type")
	}
	h.Set(name, key)
	log.Set(name, "********")
	return nil
}
