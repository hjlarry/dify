package adapter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a *AgentBackend) CheckpointHome(ctx context.Context, in domain.AgentHomeRequest) (string, error) {
	if in.Tenant == "" || in.Agent == "" || in.ID == "" || in.BindingRef == "" {
		return "", domain.ErrAgentRequest
	}
	ctx, cancel := context.WithTimeout(ctx, a.idle)
	defer cancel()
	res, err := a.send(ctx, "/home-snapshots/from-binding", in, "application/json")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return "", domain.ErrAgentBinding
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if res.StatusCode >= 400 {
		var envelope struct {
			Detail json.RawMessage `json:"detail"`
		}
		var detail struct {
			Message string `json:"message"`
		}
		if err == nil && len(raw) <= 65536 && json.Unmarshal(raw, &envelope) == nil {
			if json.Unmarshal(envelope.Detail, &detail) != nil {
				_ = json.Unmarshal(envelope.Detail, &detail.Message)
			}
		}
		return "", &domain.AgentHomeFailure{TooLarge: res.StatusCode == http.StatusRequestEntityTooLarge, Message: detail.Message}
	}
	var response map[string]*string
	if res.StatusCode < 200 || res.StatusCode >= 300 || err != nil || len(raw) > 65536 || json.Unmarshal(raw, &response) != nil || len(response) != 1 {
		return "", domain.ErrAgentUnavailable
	}
	ref, ok := response["snapshot_ref"]
	if !ok || ref != nil && strings.TrimSpace(*ref) == "" {
		return "", domain.ErrAgentUnavailable
	}
	if ref == nil {
		return "", nil
	}
	return *ref, nil
}

func (a *AgentBackend) DeleteHome(ctx context.Context, ref string) error {
	if ref == "" {
		return domain.ErrAgentRequest
	}
	ctx, cancel := context.WithTimeout(ctx, a.idle)
	defer cancel()
	res, err := a.request(ctx, "/home-snapshots/delete", map[string]string{"snapshot_ref": ref}, "application/json")
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}
