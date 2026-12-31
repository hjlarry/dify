package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// SpaceClient accepts only the deployment's KNOWLEDGE_FS_BASE_URL. The
// workflow never controls a URL or supplies a bearer token. Keep capability
// issuance separate from content retrieval and do not follow redirects.
type SpaceClient struct {
	ProductTimeout time.Duration
	ProductLimit   int64
	endpoint       string
	client         *http.Client
	issue          domain.IssueRetrieval
	limit          int64
}

func NewSpaceClient(endpoint string, timeout time.Duration, limit int64, issue domain.IssueRetrieval) (*SpaceClient, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") || issue == nil {
		return nil, domain.ErrRetrieval
	}
	if timeout <= 0 {
		timeout = 75 * time.Second
	}
	if limit <= 0 || limit > 4<<20 {
		limit = 4 << 20
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: timeout}).DialContext, MaxResponseHeaderBytes: 1 << 20, MaxIdleConnsPerHost: 8, IdleConnTimeout: 45 * time.Second, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &SpaceClient{endpoint: strings.TrimRight(endpoint, "/"), client: client, issue: issue, limit: limit}, nil
}
func (c *SpaceClient) Close() { c.client.CloseIdleConnections() }

func spacePayload(q domain.SpaceQuery) ([]byte, string, error) {
	if !q.Caller.Valid() || q.ControlSpace == "" || uuid.Validate(q.QueryID) != nil || (strings.TrimSpace(q.Query) == "" && len(q.Images) == 0) || utf8.RuneCountInString(q.Query) > 16000 || len(q.Images) > 4 {
		return nil, "", domain.ErrRetrieval
	}
	body := domain.Object{"query": strings.TrimSpace(q.Query), "queryId": q.QueryID, "includeText": true}
	if q.Mode != "" {
		if q.Mode != "fast" && q.Mode != "deep" && q.Mode != "research" {
			return nil, "", domain.ErrRetrieval
		}
		body["mode"] = q.Mode
	}
	if len(q.Filters) > 0 {
		body["filters"] = q.Filters
	}
	var grants string
	if len(q.Images) > 0 {
		images, header, err := domain.SpaceImages(q.Images, false)
		if err != nil {
			return nil, "", err
		}
		body["queryImages"], grants = images, header
	}
	b, err := json.Marshal(body)
	if err != nil || len(b) > 64<<10 {
		return nil, "", domain.ErrRetrieval
	}
	return b, grants, nil
}

func (c *SpaceClient) Retrieve(ctx context.Context, q domain.SpaceQuery) (domain.SpaceResult, error) {
	var result domain.SpaceResult
	b, grants, err := spacePayload(q)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	cap, err := c.issue(ctx, q.Caller, q.ControlSpace)
	if err != nil {
		return result, err
	}
	if cap.Tenant != q.Caller.Tenant || cap.App != q.Caller.App || cap.ControlSpace != q.ControlSpace ||
		cap.Token == "" || cap.Trace == "" || cap.Space == "" || cap.Space == "." || cap.Space == ".." || strings.ContainsAny(cap.Space, "/\\%?#") {
		return result, domain.ErrRetrieval
	}
	endpoint := c.endpoint + "/knowledge-spaces/" + url.PathEscape(cap.Space) + "/retrieval-tests"
	data, _, err := c.post(ctx, endpoint, cap.Token, cap.Trace, grants, b, c.limit)
	if err != nil {
		return result, err
	}
	return decodeEvidence(data)
}

func (c *SpaceClient) CaptureInvestigation(ctx context.Context, g domain.SpaceGrant, r domain.SpaceReport) error {
	if !g.ValidFor(g.SpaceAccess) || g.Operation != "captureAgentKnowledgeInvestigation" || !r.Valid(g.Control) {
		return domain.ErrInvestigationRejected
	}
	b, err := json.Marshal(r)
	if err != nil || len(b) > 4<<20 {
		return domain.ErrInvestigationRejected
	}
	endpoint := c.endpoint + "/knowledge-spaces/" + url.PathEscape(g.Space) + "/agent-investigations"
	data, status, err := c.post(ctx, endpoint, g.Token, g.Trace, "", b, 64<<10)
	if err != nil {
		if status >= 300 && status < 500 && status != http.StatusTooManyRequests {
			return domain.ErrInvestigationRejected
		}
		return err
	}
	if !json.Valid(data) {
		return domain.ErrRetrieval
	}
	return nil
}

func (c *SpaceClient) post(ctx context.Context, endpoint, token, trace, grants string, b []byte, limit int64) ([]byte, int, error) {
	res, err := c.request(ctx, http.MethodPost, endpoint, token, trace, grants, b)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, domain.ErrRetrieval
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK || res.ContentLength > limit {
		return nil, res.StatusCode, domain.ErrRetrieval
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, res.StatusCode, domain.ErrRetrieval
	}
	return data, res.StatusCode, nil
}

// The product API accepts both snake_case and camelCase field spellings.
// Only normalize the declared response keys. Never rewrite evidence text.
func normalizeKeys(raw domain.Object, keys ...string) {
	for _, name := range keys {
		parts := strings.Split(name, "_")
		alias := parts[0]
		for _, s := range parts[1:] {
			alias += strings.ToUpper(s[:1]) + s[1:]
		}
		if v, ok := raw[alias]; ok {
			if _, has := raw[name]; !has {
				raw[name] = v
			}
			delete(raw, alias)
		}
	}
}

func decodeEvidence(data []byte) (domain.SpaceResult, error) {
	var result domain.SpaceResult
	var raw domain.Object
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !json.Valid(data) || d.Decode(&raw) != nil {
		return result, domain.ErrRetrieval
	}
	return validatedEvidence(raw)
}

func validatedEvidence(raw domain.Object) (domain.SpaceResult, error) {
	var result domain.SpaceResult
	normalizeKeys(raw, "trace_id", "answer_trace_id")
	metrics, _ := raw["metrics"].(domain.Object)
	normalizeKeys(metrics, "total_ms", "degradation_flags")
	items, ok := raw["items"].([]any)
	if !ok || len(items) > 100 || metrics["total_ms"] == nil {
		return result, domain.ErrRetrieval
	}
	for _, value := range items {
		item, _ := value.(domain.Object)
		normalizeKeys(item, "node_id", "projection_ids")
		citation, _ := item["citation"].(domain.Object)
		normalizeKeys(citation, "artifact_hash", "document_asset_id", "document_title", "document_version", "knowledge_space_name", "logical_document_id", "logical_document_revision", "section_path", "page_number", "start_offset", "end_offset")
		hash, _ := citation["artifact_hash"].(string)
		asset, _ := citation["document_asset_id"].(string)
		version, _ := citation["document_version"].(json.Number)
		n, err := version.Int64()
		path, valid := citation["section_path"].([]any)
		if hash == "" || asset == "" || err != nil || n <= 0 || !valid || len(path) > 64 || item["score"] == nil || item["projection_ids"] == nil || item["sources"] == nil {
			return result, domain.ErrRetrieval
		}
		for _, part := range path {
			if _, ok := part.(string); !ok {
				return result, domain.ErrRetrieval
			}
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return result, domain.ErrRetrieval
	}
	decoded := json.NewDecoder(bytes.NewReader(b))
	decoded.UseNumber()
	if decoded.Decode(&result) != nil || result.Trace == "" || result.Metrics.TotalMS < 0 || result.Mode != "fast" && result.Mode != "deep" && result.Mode != "research" {
		return domain.SpaceResult{}, domain.ErrRetrieval
	}
	for _, item := range result.Items {
		if item.Node == "" || len(item.Projections) > 128 || len(item.Sources) > 4 || utf8.RuneCountInString(item.Text) > 8192 {
			return domain.SpaceResult{}, domain.ErrRetrieval
		}
		for _, source := range item.Sources {
			switch source {
			case "dense", "fts", "pageindex", "visual":
			default:
				return domain.SpaceResult{}, domain.ErrRetrieval
			}
		}
	}
	return result, nil
}

func (c *SpaceClient) request(ctx context.Context, method, endpoint, token, trace, grants string, body []byte) (*http.Response, error) {
	req, err := newSpaceRequest(ctx, method, endpoint, token, trace, grants, body)
	if err != nil {
		return nil, err
	}
	return c.client.Do(req)
}

func newSpaceRequest(ctx context.Context, method, endpoint, token, trace, grants string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, domain.ErrRetrieval
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Trace-Id", trace)
	req.Header.Set("X-KnowledgeFS-Error-Contract", "2")
	if grants != "" {
		req.Header.Set(domain.ImageGrantHeader, grants)
	}
	return req, nil
}
