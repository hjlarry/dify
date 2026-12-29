package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var _ domain.CallBackend = (*AgentBackend)(nil)

func (a *AgentBackend) readCall(ctx context.Context, path string, limit int64, out any) error {
	ctx, cancel := context.WithTimeout(ctx, a.idle)
	defer cancel()
	res, err := a.request(ctx, "/runs/"+path, nil, "application/json")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(raw)) > limit || json.Unmarshal(raw, out) != nil {
		return domain.ErrAgentUnavailable
	}
	return nil
}

// The lookup endpoint takes a digest. Neither an admission miss nor a
// transport error is permission to POST the request again.
func (a *AgentBackend) FindAdmission(ctx context.Context, key string) (string, error) {
	if !domain.CallText(key, 255) {
		return "", domain.ErrAgentRequest
	}
	hash := sha256.Sum256([]byte(key))
	var run domain.AgentRun
	err := a.readCall(ctx, "admissions/"+hex.EncodeToString(hash[:]), 65536, &run)
	if errors.Is(err, domain.ErrAgentMissing) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if uuid.Validate(run.ID) != nil || !validRun(run.ID) {
		return "", domain.ErrAgentUnavailable
	}
	switch run.Status {
	case "running", "succeeded", "failed", "cancelled":
		return run.ID, nil
	}
	return "", domain.ErrAgentUnavailable
}

func (a *AgentBackend) CallEvents(ctx context.Context, run, cursor string) (domain.AgentEventPage, error) {
	var page domain.AgentEventPage
	if !validRun(run) || uuid.Validate(run) != nil || !domain.CallText(cursor, 255) {
		return page, domain.ErrAgentRequest
	}
	var response struct {
		Run    string            `json:"run_id"`
		Events []json.RawMessage `json:"events"`
		Next   string            `json:"next_cursor"`
	}
	err := a.readCall(ctx, url.PathEscape(run)+"/events?after="+url.QueryEscape(cursor)+"&limit=100", 64<<20, &response)
	if err != nil {
		return page, err
	}
	if response.Run != run {
		return page, domain.ErrAgentRunMismatch
	}
	if response.Events == nil || len(response.Events) > 100 || response.Next != "" && !domain.CallText(response.Next, 255) {
		return page, domain.ErrAgentStream
	}
	events := make([]domain.AgentEvent, len(response.Events))
	for i, data := range response.Events {
		e, err := decodeAgentEvent(sse.Frame{Data: data}, run)
		if e.Run != "" && e.Run != run {
			return page, domain.ErrAgentRunMismatch
		}
		if err != nil {
			return page, err
		}
		events[i] = e
	}
	if response.Next == "" {
		response.Next = cursor
	}
	return domain.AgentEventPage{Events: events, Next: response.Next}, nil
}
