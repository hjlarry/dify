package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var productPlaceholder = regexp.MustCompile(`\{([A-Za-z]+)\}`)
var imageGrantValue = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func productChild(kind, name string) bool {
	if name == "id" {
		return true
	}
	switch kind {
	case "source":
		return name == "sourceId"
	case "document":
		return name == "documentId"
	case "query":
		return name == "traceId"
	case "job":
		return name == "runId" || name == "batchId" || name == "jobId" || name == "taskId"
	}
	return false
}

func productPath(space, resource string, op domain.ProductOperation, v domain.ProductCall) (string, error) {
	// A job may be addressed directly, or under a document/space. Only
	// secondary selectors, such as a revision or task kind, come from Path.
	nested := strings.HasPrefix(op.Path, "/knowledge-spaces/")
	path := op.Path
	used := 0
	bound := false
	for _, p := range productPlaceholder.FindAllStringSubmatch(op.Path, -1) {
		name := p[1]
		value := ""
		switch {
		case name == "id" && (nested || op.Resource == "knowledge_space" || op.Resource == "namespace"):
			value = space
		case resource != "" && productChild(op.Resource, name):
			value = resource
			bound = true
		default:
			value = v.Path[name]
			used++
		}
		if value == "" || strings.TrimSpace(value) != value || value == "." || value == ".." || strings.ContainsAny(value, "/\\%?#{}") || !utf8.ValidString(value) || utf8.RuneCountInString(value) > 1000 || strings.IndexFunc(value, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			return "", domain.ErrProductRequest
		}
		path = strings.Replace(path, p[0], url.PathEscape(value), 1)
	}
	if used != len(v.Path) || resource != "" && !bound || strings.ContainsAny(path, "{}") {
		return "", domain.ErrProductRequest
	}
	query := url.Values{}
	for k, val := range v.Query {
		if k == "knowledgeSpaceId" || k == "knowledge_space_id" || !utf8.ValidString(val) {
			return "", domain.ErrProductRequest
		}
		query.Set(k, val)
	}
	if !nested && (op.Resource == "job" || op.Resource == "query" || op.Resource == "research_task" || op.Resource == "upload_session" && op.Transport == "binary") {
		query.Set("knowledgeSpaceId", space)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path, nil
}

func (c *SpaceClient) productRequest(ctx context.Context, g domain.SpaceGrant, v domain.ProductCall, transport string) (*http.Request, int64, error) {
	op, ok := domain.ProductSpec(g.Operation)
	if _, err := g.Policy(); err != nil || !ok || !g.Product || !g.ValidFor(g.SpaceAccess) || uuid.Validate(g.Space) != nil || op.Transport != transport || op.MaxResponse <= 0 {
		return nil, 0, domain.ErrProductOperation
	}
	path, err := productPath(g.Space, g.Resource, op, v)
	if err != nil {
		return nil, 0, err
	}
	_, query, _ := strings.Cut(path, "?")
	size := int64(len(query))
	var data []byte
	if v.Payload != nil {
		if body, ok := v.Payload.(domain.Object); ok {
			for _, k := range []string{"knowledgeSpaceId", "knowledge_space_id"} {
				if id, present := body[k]; present && id != g.Space {
					return nil, 0, domain.ErrProductRequest
				}
			}
		}
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(v.Payload) != nil {
			return nil, 0, domain.ErrProductRequest
		}
		data = bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
		size += int64(len(data))
	}
	if key := v.Idempotency; key != "" {
		if domain.ProductIdempotency(key) != nil {
			return nil, 0, domain.ErrProductRequest
		}
		size += int64(len("Idempotency-Key") + len(key) + 4)
	}
	if images := v.Images; images != "" {
		if g.Operation != "retrieveEvidence" || len(images) > 6<<10 || !imageGrantValue.MatchString(images) {
			return nil, 0, domain.ErrProductRequest
		}
		size += int64(len(domain.ImageGrantHeader) + len(images) + 4)
	}
	if size > op.MaxRequest {
		return nil, 0, domain.SpaceRejection(413)
	}
	req, err := newSpaceRequest(ctx, op.Method, c.endpoint+path, g.Token, g.Trace, v.Images, data)
	if err != nil {
		return nil, 0, domain.ErrProductOperation
	}
	if v.Upload != nil {
		if v.Payload != nil || v.Idempotency != "" || v.Images != "" || len(v.Path)+len(v.Query) != 0 {
			return nil, 0, domain.ErrProductRequest
		}
		if err := setUploadBody(req, op, *v.Upload); err != nil {
			return nil, 0, err
		}
	}
	if v.Idempotency != "" {
		req.Header.Set("Idempotency-Key", v.Idempotency)
	}
	limit := c.ProductLimit
	if limit <= 0 {
		limit = 4 << 20
	}
	return req, min(limit, op.MaxResponse), nil
}

func (c *SpaceClient) ProductJSON(ctx context.Context, g domain.SpaceGrant, v domain.ProductCall) (any, error) {
	if c.ProductTimeout > 0 && g.Operation != "retrieveEvidence" && g.Operation != "captureAgentKnowledgeInvestigation" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.ProductTimeout)
		defer cancel()
	}
	transport := "json"
	if v.Upload != nil {
		switch g.Operation {
		case "createDocument":
			transport = "multipart"
		case "uploadSmallFile":
			transport = "binary"
		default:
			return nil, domain.ErrProductOperation
		}
	}
	req, limit, err := c.productRequest(ctx, g, v, transport)
	if err != nil {
		return nil, err
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, knowledgeTransportError(ctx, err)
	}
	defer func() { _ = res.Body.Close() }()
	return productReply(ctx, res, limit)
}

func productReply(ctx context.Context, res *http.Response, limit int64) (any, error) {
	if res.ContentLength > limit {
		return nil, domain.ErrRetrieval
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, knowledgeTransportError(ctx, err)
	}
	if int64(len(raw)) > limit {
		return nil, domain.ErrRetrieval
	}
	if res.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	jsonType := media == "application/json" || strings.HasSuffix(media, "+json")
	var out any
	valid := utf8.Valid(raw) && json.Valid(raw)
	if valid {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		valid = d.Decode(&out) == nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, _ := out.(domain.Object)
		return nil, domain.ProductError(res.StatusCode, body, jsonType)
	}
	if !jsonType || !valid {
		return nil, domain.ErrRetrieval
	}
	return out, nil
}
