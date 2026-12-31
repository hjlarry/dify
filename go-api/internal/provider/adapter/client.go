// Package adapter implements Dify's private plugin daemon HTTP protocol.
package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

const maxBody = 64 << 20

type Client struct {
	Meter domain.Meter
	base  *url.URL
	key   string
	http  *http.Client
}

func New(base, key string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, domain.ErrDaemon
	}
	return &Client{base: u, key: key, http: &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{MaxIdleConns: 100, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 1 << 20},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

type request struct {
	tenant, method, path string
	plugin, identifier   string
	query                url.Values
	data                 any
}

func (c *Client) send(ctx context.Context, in request) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if uuid.Validate(in.tenant) != nil || strings.ContainsAny(in.tenant, "/?#%") || strings.ContainsAny(in.path, "?#%\\") || strings.Contains(in.path, "..") {
		return nil, domain.ErrPluginIdentity
	}
	if c.key == "" {
		return nil, domain.ErrDaemon
	}
	endpoint := c.base.JoinPath("plugin", in.tenant, in.path)
	endpoint.RawQuery = in.query.Encode()
	var content io.Reader
	media := "application/json"
	if file, ok := in.data.(upload); ok {
		var err error
		content, media, err = file.multipart()
		if err != nil {
			return nil, err
		}
	} else if in.data != nil {
		body, err := json.Marshal(in.data)
		if err != nil {
			return nil, domain.ErrInvalid
		}
		content = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, in.method, endpoint.String(), content)
	if err != nil {
		return nil, domain.ErrDaemon
	}
	req.Header.Set("X-Api-Key", c.key)
	if in.data != nil {
		req.Header.Set("Content-Type", media)
	}
	if in.plugin != "" {
		req.Header.Set("X-Plugin-ID", in.plugin)
	}
	if in.identifier != "" {
		req.Header.Set("X-Plugin-Unique-Identifier", in.identifier)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, domain.ErrDaemon
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_ = res.Body.Close()
		return nil, &domain.PluginError{Status: res.StatusCode}
	}
	return res, nil
}

type envelope struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// Daemon error bodies can contain passwords or provider inputs. Only pass
// recognized error kinds, numeric codes and transport status to the host.
func classify(code int, message string) error {
	kind := "PluginDaemonInnerError"
	var payload struct {
		Kind    string `json:"error_type"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(message), &payload) == nil {
		if payload.Kind == "PluginDaemonInternalServerError" && strings.Contains(strings.ToLower(payload.Message), "record not found") {
			kind = "RecordNotFound"
		}
		if payload.Kind == "PluginInvokeError" {
			kind = payload.Kind
			var cause struct {
				Kind string `json:"error_type"`
			}
			if json.Unmarshal([]byte(payload.Message), &cause) == nil {
				payload.Kind = cause.Kind
			}
		}
		switch payload.Kind {
		case "InvokeRateLimitError", "InvokeAuthorizationError", "InvokeBadRequestError", "InvokeConnectionError", "InvokeServerUnavailableError", "NotImplementedError", "CredentialsValidateFailedError", "PluginNotFoundError", "PluginDaemonBadRequestError", "PluginUniqueIdentifierError", "PluginPermissionDeniedError", "PluginInvokeError", "PluginDaemonInnerError", "PluginNotInstalledError":
			kind = payload.Kind
		}
	}
	return &domain.PluginError{Code: code, Kind: kind}
}

func unwrap(b []byte) (json.RawMessage, error) {
	var rep envelope
	if json.Unmarshal(b, &rep) != nil || rep.Code == nil {
		return nil, domain.ErrProtocol
	}
	if *rep.Code != 0 {
		return nil, classify(*rep.Code, rep.Message)
	}
	if len(rep.Data) == 0 || bytes.Equal(rep.Data, []byte("null")) {
		return nil, domain.ErrProtocol
	}
	return rep.Data, nil
}

func decode(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return domain.ErrProtocol
	}
	return nil
}

func (c *Client) unary(ctx context.Context, in request, out any) error {
	res, err := c.send(ctx, in)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return domain.ErrDaemon
	}
	if len(b) > maxBody {
		return domain.ErrProtocol
	}
	data, err := unwrap(b)
	if err != nil {
		return err
	}
	return decode(data, out)
}

type payload struct {
	User         string        `json:"user_id,omitempty"`
	App          string        `json:"app_id,omitempty"`
	Conversation string        `json:"conversation_id,omitempty"`
	Message      string        `json:"message_id,omitempty"`
	Data         domain.Object `json:"data"`
	Context      domain.Object `json:"context,omitempty"`
}

func pluginPayload(d domain.Dispatch, route string, data domain.Object) payload {
	data["provider"] = d.ID.Name
	if route != "oauth/get_authorization_url" && route != "oauth/get_credentials" {
		data["credentials"] = d.Credentials
	}
	body := payload{User: d.User, App: d.App, Data: data}
	if strings.HasPrefix(route, "tool/") {
		body.Conversation, body.Message = d.Conversation, d.Message
	}
	return body
}

func (c *Client) stream(ctx context.Context, d domain.Dispatch, route string, data domain.Object, emit func(json.RawMessage) error) error {
	return c.dispatch(ctx, d, route, pluginPayload(d, route, data), emit)
}

// Synchronous callbacks apply backpressure. Cancellation and early termination
// close the upstream response without leaving a relay goroutine behind.
func (c *Client) dispatch(ctx context.Context, d domain.Dispatch, route string, body payload, emit func(json.RawMessage) error) error {
	if err := d.ID.Check(d.Identifier); err != nil {
		return err
	}
	res, err := c.send(ctx, request{tenant: d.Tenant, method: "POST", path: "dispatch/" + route, plugin: d.ID.Plugin, identifier: d.Identifier, data: body})
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	scanner := bufio.NewScanner(res.Body)
	scanner.Buffer(make([]byte, 32<<10), maxBody)
	received := false
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if len(line) == 0 {
			continue
		}
		chunk, err := unwrap(line)
		if err != nil {
			if route == dynamicPath && len(d.Credentials) == 0 {
				return anonymousParameterError(line, err)
			}
			return err
		}
		if err = emit(chunk); err != nil {
			return err
		}
		received = true
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanner.Err() != nil {
		return domain.ErrDaemon
	}
	if !received {
		return domain.ErrProtocol
	}
	return nil
}

var errFirstReply = errors.New("received daemon reply")

func (c *Client) first(ctx context.Context, d domain.Dispatch, route string, data domain.Object, out any) error {
	err := c.stream(ctx, d, route, data, func(chunk json.RawMessage) error {
		if err := decode(chunk, out); err != nil {
			return err
		}
		return errFirstReply
	})
	if errors.Is(err, errFirstReply) {
		return nil
	}
	return err
}
