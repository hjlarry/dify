package adapter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// ReadKnowledge uses the operation and resource from a fresh capability.
// Tool arguments may supply filters, never a target host, space or document.
func (c *SpaceClient) ReadKnowledge(ctx context.Context, g domain.SpaceGrant, args domain.Object) (domain.Object, error) {
	if _, err := g.Policy(); err != nil || g.Connection == "" && len(g.SummarySpaces) == 0 || !g.ValidFor(g.SpaceAccess) || uuid.Validate(g.Space) != nil {
		return nil, domain.ErrSpaceDenied
	}
	path := "/knowledge-spaces/" + url.PathEscape(g.Space)
	resource := url.PathEscape(g.Resource)
	query := url.Values{}
	str := func(key string) string { v, _ := args[key].(string); return v }
	limit := func(n int) string { v, _ := args["limit"].(int); return strconv.Itoa(cmp.Or(v, n)) }
	cursor := func() {
		if s := str("cursor"); s != "" {
			query.Set("cursor", s)
		}
	}
	var body domain.Object
	size := int64(1 << 20)
	switch g.Operation {
	case "batchSpaceSummaries":
		for _, id := range g.Spaces {
			if uuid.Validate(id) != nil {
				return nil, domain.ErrSpaceDenied
			}
		}
		path = "/internal/knowledge-spaces/product-summaries/batch"
		body = domain.Object{"knowledgeSpaceIds": g.Spaces}
	case "retrieveEvidence":
		path += "/retrieval-tests"
		size = 4 << 20
		body = domain.Object{"query": strings.TrimSpace(str("query")), "includeText": true}
		if m := str("mode"); m != "" {
			body["mode"] = m
		}
	case "listKnowledgeFs", "grepKnowledgeFs":
		query.Set("path", cmp.Or(str("path"), "/knowledge"))
		cursor()
		if g.Operation == "listKnowledgeFs" {
			path += "/fs/ls"
			query.Set("limit", limit(50))
		} else {
			path += "/fs/grep"
			query.Set("limit", limit(20))
			query.Set("q", strings.TrimSpace(str("pattern")))
			query.Set("timeoutMs", "6000")
		}
	case "catKnowledgeFs":
		path += "/fs/cat"
		query.Set("path", str("path"))
		cursor()
	case "openNodeKnowledgeFs":
		path += "/fs/open_node"
		query.Set("nodeId", str("nodeId"))
	case "listLogicalDocuments":
		path += "/logical-documents"
		size = 2 << 20
		query.Set("limit", limit(50))
		cursor()
	case "getLogicalDocument":
		path += "/logical-documents/" + resource
		size = 512 << 10
	case "getDocumentOutline":
		path += "/documents/" + resource + "/outline"
		size = 4 << 20
	case "listDocumentChunks":
		revision, _ := args["revision"].(int)
		if revision < 1 {
			return nil, domain.ErrSpaceRequest
		}
		path += "/documents/" + resource + "/revisions/" + strconv.Itoa(revision) + "/chunks"
		size = 4 << 20
		cursor()
	case "getTidySettings":
		path += "/tidy/settings"
	case "getTidySummary":
		path += "/tidy/summary"
	case "listTidyFindings":
		path += "/tidy/findings"
		query.Set("status", cmp.Or(str("status"), "open"))
		if s := str("kind"); s != "" {
			query.Set("kind", s)
		}
		cursor()
	default:
		return nil, domain.ErrSpaceDenied
	}
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		var err error
		data, err = json.Marshal(body)
		if err != nil || len(data) > 64<<10 {
			return nil, domain.ErrSpaceRequest
		}
	} else if q := query.Encode(); q != "" {
		if len(q) > 16<<10 {
			return nil, domain.ErrSpaceRequest
		}
		path += "?" + q
	}
	return c.knowledgeJSON(ctx, g, method, path, data, size, domain.KnowledgeRejection)
}

// The MCP and product APIs have distinct public error contracts. Only a
// decoded JSON body reaches their sanitizers, never transport errors.
func (c *SpaceClient) knowledgeJSON(ctx context.Context, g domain.SpaceGrant, method, path string, data []byte, size int64, reject func(int, domain.Object) error) (domain.Object, error) {
	if c.ProductTimeout > 0 && g.Operation != "retrieveEvidence" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.ProductTimeout)
		defer cancel()
	}
	res, err := c.request(ctx, method, c.endpoint+path, g.Token, g.Trace, "", data)
	if err != nil {
		return nil, knowledgeTransportError(ctx, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.ContentLength > size {
		return nil, domain.ErrRetrieval
	}
	payload, err := io.ReadAll(io.LimitReader(res.Body, size+1))
	if err != nil {
		return nil, knowledgeTransportError(ctx, err)
	}
	if int64(len(payload)) > size {
		return nil, domain.ErrRetrieval
	}
	media, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	media = strings.ToLower(strings.TrimSpace(media))
	var result domain.Object
	if (media == "application/json" || strings.HasSuffix(media, "+json")) && utf8.Valid(payload) {
		d := json.NewDecoder(bytes.NewReader(payload))
		d.UseNumber()
		if !json.Valid(payload) || d.Decode(&result) != nil {
			result = nil
		}
	} else if res.StatusCode == 404 {
		return nil, domain.ErrRetrieval
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, reject(res.StatusCode, result)
	}
	if result == nil {
		return nil, domain.ErrRetrieval
	}
	if g.Operation == "retrieveEvidence" {
		if _, err := validatedEvidence(result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func knowledgeTransportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return domain.ErrRetrieval
}
