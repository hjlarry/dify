package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const bindingFiles = "/execution-bindings/files/"

// File conversion can take longer than a run stream's header timeout.
// Keep the streaming timeout intact and bound the entire transfer instead.
func (a *AgentBackend) Inspector(download time.Duration) *AgentBackend {
	if download <= 0 {
		download = 240 * time.Second
	}
	inspector := *a
	client := *a.client
	transport := client.Transport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 0
	client.Transport, inspector.download = transport, download
	inspector.client = &client
	return &inspector
}

func (a *AgentBackend) inspectBinding(ctx context.Context, op string, payload map[string]any, dest any) error {
	timeout := a.idle
	if op == "download" && a.download > 0 {
		timeout = a.download
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := a.send(ctx, bindingFiles+op, payload, "application/json")
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 65537))
		failure := agentFailure(res.StatusCode, raw)
		if failure.Code == "" {
			failure.Code = "agent_backend_error"
		}
		if failure.Message == "" {
			failure.Message = "Agent backend request failed."
		}
		return failure
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit || res.StatusCode < 200 || res.StatusCode >= 300 {
		return domain.ErrAgentUnavailable
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dest) != nil || decoder.Decode(new(any)) != io.EOF {
		return domain.ErrAgentUnavailable
	}
	return nil
}

func (a *AgentBackend) ListBindingFiles(ctx context.Context, ref, path string) (domain.BindingList, error) {
	var result domain.BindingList
	if err := a.inspectBinding(ctx, "list", map[string]any{"backend_binding_ref": ref, "path": path}, &result); err != nil {
		return result, err
	}
	if result.Path == nil || result.Entries == nil || result.Truncated == nil {
		return result, domain.ErrAgentUnavailable
	}
	for _, e := range result.Entries {
		if e.Name == nil {
			return result, domain.ErrAgentUnavailable
		}
		switch e.Type {
		case "file", "dir", "symlink", "other":
		default:
			return result, domain.ErrAgentUnavailable
		}
	}
	return result, nil
}

func (a *AgentBackend) ReadBindingFile(ctx context.Context, ref, path string) (domain.BindingRead, error) {
	var result domain.BindingRead
	if err := a.inspectBinding(ctx, "read", map[string]any{"backend_binding_ref": ref, "path": path, "max_bytes": 262144}, &result); err != nil {
		return result, err
	}
	if result.Path == nil || result.Binary == nil || result.Truncated == nil {
		return result, domain.ErrAgentUnavailable
	}
	return result, nil
}

func (a *AgentBackend) DownloadBindingFile(ctx context.Context, ref, path string, identity map[string]any) (string, error) {
	var response struct {
		Reference string `json:"reference"`
	}
	if err := a.inspectBinding(ctx, "download", map[string]any{"backend_binding_ref": ref, "path": path, "execution_context": identity}, &response); err != nil {
		return "", err
	}
	if strings.TrimSpace(response.Reference) == "" {
		return "", domain.ErrAgentUnavailable
	}
	return response.Reference, nil
}

// Backend errors are public only through their documented detail fields.
func agentFailure(status int, raw []byte) *domain.AgentBackendFailure {
	failure := &domain.AgentBackendFailure{Status: status}
	var envelope struct {
		Detail json.RawMessage `json:"detail"`
	}
	if len(raw) <= 65536 && json.Unmarshal(raw, &envelope) == nil {
		var detail struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(envelope.Detail, &detail) != nil {
			_ = json.Unmarshal(envelope.Detail, &detail.Message)
		}
		failure.Code, failure.Message = detail.Code, detail.Message
	}
	return failure
}

// Only the Agent service holds provider credentials. A failed request is
// retried at the next scheduled scan, never within this collection attempt.
func (a *AgentBackend) CollectSandboxUsage(ctx context.Context, project string) error {
	if project == "" || a.token == "" {
		return domain.ErrAgentRequest
	}
	ctx, cancel := context.WithTimeout(ctx, 260*time.Second)
	defer cancel()
	res, err := a.send(ctx, "/internal/e2b/usage/collect", map[string]string{"project_id": project}, "application/json")
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return domain.ErrAgentUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	var result map[string]any
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &result) != nil || result["completed"] != true {
		return domain.ErrAgentUnavailable
	}
	return nil
}
