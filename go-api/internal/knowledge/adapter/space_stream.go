package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (c *SpaceClient) ProductStream(ctx context.Context, input domain.ProductStream) (domain.SpaceEvents, error) {
	var empty domain.SpaceEvents
	operation := "createQuery"
	if input.Task != "" {
		operation = "streamResearchTask"
	}
	op, ok := domain.ProductSpec(operation)
	if !ok || op.Transport != "sse" || input.Trace == "" || input.Token == "" || input.Space == "" {
		return empty, domain.ErrProductOperation
	}
	path, err := productPath(input.Space, input.Task, op, domain.ProductCall{Query: input.Query})
	if err != nil {
		return empty, err
	}
	var data []byte
	if input.Task == "" {
		if len(input.Query) > 0 || input.Payload["knowledgeSpaceId"] != input.Space {
			return empty, domain.ErrProductRequest
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if enc.Encode(input.Payload) != nil {
			return empty, domain.ErrProductRequest
		}
		data = bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	} else if input.Payload != nil {
		return empty, domain.ErrProductRequest
	}
	_, query, _ := strings.Cut(path, "?")
	if int64(len(data)+len(query)) > op.MaxRequest {
		return empty, domain.SpaceRejection(413)
	}
	req, err := newSpaceRequest(ctx, op.Method, c.endpoint+path, input.Token, input.Trace, "", data)
	if err != nil {
		return empty, domain.ErrRetrieval
	}
	req.Header.Set("Accept", "text/event-stream")
	// Keep the connection and TLS limits, but a query can outlive the JSON
	// request deadline. The browser context owns the lifetime of this read.
	client := http.Client{Transport: c.client.Transport, CheckRedirect: c.client.CheckRedirect}
	res, err := client.Do(req)
	if err != nil {
		return empty, knowledgeTransportError(ctx, err)
	}
	h := res.Header
	encoding := strings.ToLower(strings.TrimSpace(h.Get("Content-Encoding")))
	media, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	success := res.StatusCode >= 200 && res.StatusCode < 300
	valid := media == "text/event-stream"
	if !success {
		valid = media == "application/json" || strings.HasSuffix(media, "+json")
	}
	if !valid || len(h.Values("Content-Type")) != 1 || len(h.Values("Content-Encoding")) > 1 || encoding != "" && encoding != "identity" {
		_ = res.Body.Close()
		return empty, domain.ErrRetrieval
	}
	headers := map[string]string{}
	for _, key := range []string{"Cache-Control", "Content-Type", "Retry-After", "X-Accel-Buffering", "X-Query-Run-Id", "X-Session-Id", "X-Trace-Id"} {
		if v := h.Get(key); v != "" {
			headers[key] = v
		}
	}
	return domain.SpaceEvents{Status: res.StatusCode, Headers: headers, Body: res.Body}, nil
}
