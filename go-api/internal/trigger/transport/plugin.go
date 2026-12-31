package transport

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
)

func (a API) plugin(w http.ResponseWriter, r *http.Request) {
	endpoint := r.PathValue("endpoint")
	uid, err := uuid.Parse(endpoint)
	if err != nil || uid.String() != endpoint || uid.Version() != 4 || uid.Variant() != uuid.RFC4122 || a.Plugins.Store == nil {
		pluginError(w, domain.ErrEndpoint)
		return
	}
	ctx := r.Context()
	sub, err := a.Plugins.Store.Endpoint(ctx, endpoint)
	var draft *provider.TriggerValidation
	if errors.Is(err, domain.ErrEndpoint) && a.Plugins.Drafts != nil {
		draft, err = a.Plugins.Drafts.TriggerValidation(ctx, endpoint)
		if err == nil && draft == nil {
			err = domain.ErrEndpoint
		}
	}
	if err != nil {
		pluginError(w, err)
		return
	}
	raw, err := wireRequest(w, r)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			htmlError(w, 413, "The data value transmitted exceeds the capacity limit.")
			return
		}
		pluginError(w, domain.ErrPluginResponse)
		return
	}
	if draft != nil {
		a.validateDraft(w, r, *draft, raw)
		return
	}
	callback, reply, err := a.Plugins.Dispatch(ctx, sub, raw)
	if err != nil {
		pluginError(w, err)
		return
	}
	res, err := parseReply(reply)
	if err != nil {
		pluginError(w, domain.ErrPluginResponse)
		return
	}
	if err = a.Plugins.Accept(ctx, callback); err != nil {
		pluginError(w, err)
		return
	}
	writePluginReply(w, r, res)
}

type pluginReply struct {
	status int
	header http.Header
	body   []byte
}

func writePluginReply(w http.ResponseWriter, r *http.Request, res pluginReply) {
	// Go supplies message framing. Preserve repeated application headers.
	for _, line := range res.header.Values("Connection") {
		for _, name := range strings.Split(line, ",") {
			res.header.Del(strings.TrimSpace(name))
		}
	}
	for _, key := range []string{"Connection", "Content-Length", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		res.header.Del(key)
	}
	w.Header()["Content-Type"] = nil
	for key, values := range res.header {
		w.Header()[key] = values
	}
	w.WriteHeader(res.status)
	if r.Method != "HEAD" && res.status != 204 && res.status != 304 {
		_, _ = w.Write(res.body)
	}
}

// The SDK signs and parses this inner HTTP/1.1 message. Do not encode the
// query again or let net/http add a user agent, compression or chunk framing.
func wireRequest(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var raw bytes.Buffer
	path := r.URL.Path
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	_, _ = fmt.Fprintf(&raw, "%s %s HTTP/1.1\r\n", r.Method, path)
	header := r.Header.Clone()
	header.Set("Host", r.Host)
	if r.ContentLength > 0 {
		header.Set("Content-Length", strconv.FormatInt(r.ContentLength, 10))
	}
	for name, values := range header {
		if len(values) > 1 {
			header.Set(name, strings.Join(values, ","))
		}
	}
	if err := header.Write(&raw); err != nil {
		return nil, err
	}
	raw.WriteString("\r\n")
	if _, err := io.Copy(&raw, http.MaxBytesReader(w, r.Body, 64<<20)); err != nil {
		return nil, err
	}
	return raw.Bytes(), nil
}

func parseReply(wire []byte) (pluginReply, error) {
	reader := bufio.NewReader(bytes.NewReader(wire))
	res, err := http.ReadResponse(reader, nil)
	if err != nil {
		return pluginReply{}, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode > 599 {
		return pluginReply{}, domain.ErrPluginResponse
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return pluginReply{}, err
	}
	if _, err := reader.Peek(1); err != io.EOF {
		return pluginReply{}, domain.ErrPluginResponse
	}
	return pluginReply{status: res.StatusCode, header: res.Header, body: body}, nil
}

func pluginError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrEndpoint):
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":"Endpoint not found"}`)
	case errors.Is(err, domain.ErrProvider), errors.Is(err, domain.ErrSubscription):
		status, detail := 500, "Failed to get subscription by endpoint"
		if errors.Is(err, domain.ErrProvider) {
			status, detail = 404, "Trigger provider not found"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, detail)
	case errors.Is(err, domain.ErrEvent), errors.Is(err, domain.ErrPluginResponse):
		detail := "Invalid webhook request or plugin response."
		if errors.Is(err, domain.ErrEvent) {
			detail = "Plugin returned an undeclared trigger event."
		}
		httpserver.WriteJSON(w, 400, domain.Fields{"error": "Endpoint processing failed", "message": detail})
	default:
		httpserver.WriteJSON(w, 500, domain.Fields{"error": "Internal server error"})
	}
}
