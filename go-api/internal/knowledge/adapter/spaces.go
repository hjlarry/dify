package adapter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

const imageGrants = "X-Knowledge-FS-Query-Image-Grants"

// SpaceClient accepts only the deployment's KNOWLEDGE_FS_BASE_URL. The
// workflow never controls a URL or supplies a bearer token. Keep capability
// issuance separate from content retrieval and do not follow redirects.
type SpaceClient struct {
	endpoint string
	client   *http.Client
	issue    domain.IssueRetrieval
	limit    int64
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
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{MaxResponseHeaderBytes: 1 << 20, MaxIdleConnsPerHost: 8, IdleConnTimeout: 45 * time.Second, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
		images := make([]domain.Object, len(q.Images))
		auth := make([]string, len(q.Images))
		seen := map[string]bool{}
		for i, img := range q.Images {
			if img.Upload == "" || seen[img.Upload] || img.Grant == "" || len(img.Grant) > 2048 {
				return nil, "", domain.ErrRetrieval
			}
			seen[img.Upload] = true
			images[i] = domain.Object{"uploadFileId": img.Upload}
			auth[i] = img.Grant
		}
		body["queryImages"] = images
		envelope, err := json.Marshal(domain.Object{"g": auth, "v": 1})
		if err != nil {
			return nil, "", domain.ErrRetrieval
		}
		grants = base64.RawURLEncoding.EncodeToString(envelope)
		if len(grants) > 6<<10 {
			return nil, "", domain.ErrRetrieval
		}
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return result, domain.ErrRetrieval
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Authorization", "Bearer "+cap.Token)
	req.Header.Set("X-Trace-Id", cap.Trace)
	req.Header.Set("X-KnowledgeFS-Error-Contract", "2")
	if grants != "" {
		req.Header.Set(imageGrants, grants)
	}
	res, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, domain.ErrRetrieval
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > c.limit {
		return result, domain.ErrRetrieval
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, c.limit+1))
	if err != nil || int64(len(data)) > c.limit {
		return result, domain.ErrRetrieval
	}
	return decodeEvidence(data)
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
