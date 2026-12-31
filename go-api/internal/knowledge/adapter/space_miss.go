package adapter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (c *SpaceClient) CaptureRetrievalMiss(ctx context.Context, g domain.SpaceGrant, m domain.RetrievalMiss) error {
	if _, err := g.Policy(); err != nil || g.Operation != domain.WorkflowMissOperation || !g.ValidFor(g.SpaceAccess) || !m.Valid() {
		return domain.ErrSpaceRequest
	}
	body, err := json.Marshal(m)
	if err != nil || len(body) > 128<<10 {
		return domain.ErrSpaceRequest
	}
	endpoint := c.endpoint + "/knowledge-spaces/" + url.PathEscape(g.Space) + "/failed-queries/workflow-retrieval-misses"
	data, status, err := c.post(ctx, endpoint, g.Token, g.Trace, "", body, 64<<10)
	if err != nil {
		if status >= 300 && status < 500 && status != http.StatusTooManyRequests {
			return domain.ErrSpaceRequest
		}
		return err
	}
	var response domain.Object
	if err = json.Unmarshal(data, &response); err != nil {
		return domain.ErrRetrieval
	}
	normalizeKeys(response, "failed_query_id", "bad_case_id")
	failed, _ := response["failed_query_id"].(string)
	bad, _ := response["bad_case_id"].(string)
	if uuid.Validate(failed) != nil || response["bad_case_id"] != nil && uuid.Validate(bad) != nil {
		return domain.ErrSpaceRequest
	}
	switch response["verdict"] {
	case "retrieval-miss", "coverage-gap", "irrelevant", "uncertain":
		return nil
	default:
		return domain.ErrSpaceRequest
	}
}
