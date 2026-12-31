package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

type ExternalClient struct{ client *http.Client }

func NewExternalClient() *ExternalClient {
	return &ExternalClient{client: outbound.NewClient(30 * time.Second)}
}

func (c *ExternalClient) post(ctx context.Context, s domain.ExternalSettings, payload domain.Object) (*http.Response, error) {
	if _, err := s.URL(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, domain.ErrRetrieval
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(s.Endpoint, "/")+"/retrieval", bytes.NewReader(data))
	if err != nil {
		return nil, domain.ErrRetrieval
	}
	req.Header.Set("Content-Type", "application/json")
	if s.Key != "" {
		req.Header.Set("Authorization", "Bearer "+s.Key)
	}
	return c.client.Do(req)
}

func (c *ExternalClient) Check(ctx context.Context, s domain.ExternalSettings) error {
	response, err := c.post(ctx, s, domain.Object{"knowledge_id": "", "query": "", "retrieval_setting": domain.Object{"top_k": 1, "score_threshold": 0.0}})
	if err != nil {
		return domain.Invalid("Failed to connect to the external knowledge endpoint.")
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case 401, 403:
		return domain.Invalid("Forbidden: Authorization failed with the provided api_key")
	case 404, 502:
		return domain.Invalid("Failed to connect to the external knowledge endpoint.")
	}
	return nil
}

func (c *ExternalClient) Retrieve(ctx context.Context, q domain.ExternalRequest) ([]domain.ExternalRecord, error) {
	var threshold any = 0
	if q.Retrieval["score_threshold_enabled"] == true {
		if v, ok := q.Retrieval["score_threshold"]; ok {
			threshold = v
		}
	}
	resp, err := c.post(ctx, q.Settings, domain.Object{
		"query": q.Query, "knowledge_id": q.KnowledgeID, "metadata_condition": q.Filters,
		"retrieval_setting": domain.Object{"top_k": q.Retrieval["top_k"], "score_threshold": threshold},
	})
	if err != nil {
		return nil, domain.ErrRetrieval
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return nil, domain.ErrRetrieval
	}
	const maxSize = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(data) > maxSize {
		return nil, domain.ErrRetrieval
	}
	var body struct {
		Records []struct {
			Content  *string       `json:"content"`
			Title    *string       `json:"title"`
			Score    *float64      `json:"score"`
			Metadata domain.Object `json:"metadata"`
		} `json:"records"`
	}
	if json.Unmarshal(data, &body) != nil || body.Records == nil {
		return nil, domain.ErrRetrieval
	}
	records := make([]domain.ExternalRecord, 0, len(body.Records))
	for _, r := range body.Records {
		if r.Content == nil {
			return nil, domain.ErrRetrieval
		}
		records = append(records, domain.ExternalRecord{Content: *r.Content, Title: r.Title, Score: r.Score, Metadata: r.Metadata})
	}
	return records, nil
}
