package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// AgentBackend uses one deployment-managed endpoint for the entire lifecycle
// of a run. Never derive its URL or Authorization header from a workflow.
type AgentBackend struct {
	base, token           string
	client                *http.Client
	idle, delay, download time.Duration
	reconnects            int
}

func NewAgentBackend(base, token string, idle time.Duration, reconnects int) (*AgentBackend, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil || reconnects < 0 || strings.ContainsAny(token, "\r\n") {
		return nil, domain.ErrAgentRequest
	}
	if idle <= 0 {
		idle = 30 * time.Second
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DialContext:  (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			MaxIdleConns: 100, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, MaxResponseHeaderBytes: 1 << 20, ResponseHeaderTimeout: idle,
		},
	}
	return &AgentBackend{base: strings.TrimRight(u.String(), "/"), token: strings.TrimSpace(token), client: client, idle: idle, delay: time.Second, reconnects: reconnects}, nil
}

func (a *AgentBackend) Close() { a.client.CloseIdleConnections() }

func validRun(id string) bool {
	return id != "" && id != "." && id != ".." && id == strings.TrimSpace(id) && !strings.ContainsAny(id, "/\\\x00\r\n")
}

func (a *AgentBackend) send(ctx context.Context, path string, payload any, accept string) (*http.Response, error) {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, domain.ErrAgentRequest
		}
		method = http.MethodPost
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return nil, domain.ErrAgentRequest
	}
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", accept)
	res, err := a.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if method == http.MethodGet {
			return nil, domain.ErrAgentInterrupted
		}
		return nil, domain.ErrAgentUnavailable
	}
	return res, nil
}

func (a *AgentBackend) request(ctx context.Context, path string, payload any, accept string) (*http.Response, error) {
	res, err := a.send(ctx, path, payload, accept)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	_ = res.Body.Close()
	switch res.StatusCode {
	case http.StatusNotFound:
		if payload == nil && accept == "application/json" {
			return nil, domain.ErrAgentMissing
		}
	case http.StatusConflict:
		return nil, domain.ErrAgentConflict
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return nil, domain.ErrAgentRequest
	}
	return nil, domain.ErrAgentUnavailable
}

func (a *AgentBackend) post(ctx context.Context, path string, payload any) (domain.AgentRun, error) {
	ctx, cancel := context.WithTimeout(ctx, a.idle)
	defer cancel()
	res, err := a.request(ctx, "/runs"+path, payload, "application/json")
	if err != nil {
		return domain.AgentRun{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var run domain.AgentRun
	data, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(data) > 65536 || json.Unmarshal(data, &run) != nil || !validRun(run.ID) {
		return domain.AgentRun{}, domain.ErrAgentUnavailable
	}
	return run, nil
}

func (a *AgentBackend) Create(ctx context.Context, in domain.AgentRunRequest) (domain.AgentRun, error) {
	if strings.TrimSpace(in.Key) == "" || in.Composition.Version != 2 || len(in.Composition.Layers) == 0 {
		return domain.AgentRun{}, domain.ErrAgentRequest
	}
	if _, err := domain.AgentToolLimits(nil).Merge(in.ToolLimits); err != nil {
		return domain.AgentRun{}, domain.ErrAgentRequest
	}
	for _, l := range in.Composition.Layers {
		if strings.TrimSpace(l.Name) == "" {
			return domain.AgentRun{}, domain.ErrAgentRequest
		}
	}
	run, err := a.post(ctx, "", in)
	if err != nil {
		return domain.AgentRun{}, err
	}
	switch run.Status {
	case "running", "succeeded", "failed", "cancelled":
		return run, nil
	}
	return domain.AgentRun{}, domain.ErrAgentUnavailable
}

// Cancel acknowledges intent. Only the event stream can confirm cleanup.
func (a *AgentBackend) Cancel(ctx context.Context, run, reason string) error {
	if !validRun(run) {
		return domain.ErrAgentRequest
	}
	ack, err := a.post(ctx, "/"+url.PathEscape(run)+"/cancel", map[string]string{"reason": reason})
	if err != nil {
		return err
	}
	if ack.ID != run || ack.Status != "cancelled" {
		return domain.ErrAgentUnavailable
	}
	return nil
}

// Bound each blocking read, including reads that only deliver heartbeats.
// Consumer backpressure and active long-running agents have no idle deadline.
type agentReader struct {
	io.Reader
	idle   time.Duration
	cancel context.CancelFunc
}

func (r agentReader) Read(p []byte) (int, error) {
	timer := time.AfterFunc(r.idle, r.cancel)
	defer timer.Stop()
	return r.Reader.Read(p)
}

func decodeAgentEvent(f sse.Frame, run string) (domain.AgentEvent, error) {
	var e domain.AgentEvent
	d := json.NewDecoder(bytes.NewReader(f.Data))
	d.UseNumber()
	if !json.Valid(f.Data) || d.Decode(&e) != nil || e.Run != run || f.Event != "" && f.Event != e.Type || f.ID != "" && e.ID != "" && f.ID != e.ID {
		return e, domain.ErrAgentStream
	}
	if e.ID == "" {
		e.ID = f.ID
	}
	if strings.ContainsAny(e.ID, "\x00\r\n") {
		return e, domain.ErrAgentStream
	}
	if len(e.ToolLimits) > 0 {
		if !e.Terminal() {
			return e, domain.ErrAgentStream
		}
		if _, err := domain.AgentToolLimits(nil).Merge(e.ToolLimits); err != nil {
			return e, domain.ErrAgentStream
		}
	}
	switch e.Type {
	case "run_started", "run_cancelled":
	case "pydantic_ai_event":
		if e.Data == nil {
			return e, domain.ErrAgentStream
		}
	case "run_failed":
		if _, ok := e.Data["error"].(string); !ok {
			return e, domain.ErrAgentStream
		}
	case "run_succeeded":
		if _, ok := e.Data["output"]; !ok {
			return e, domain.ErrAgentStream
		}
		if _, ok := e.Data["session_snapshot"].(map[string]any); !ok {
			return e, domain.ErrAgentStream
		}
	default:
		return e, domain.ErrAgentStream
	}
	return e, nil
}

// Events resumes only a disconnected transport, never a rejected event,
// failed callback, or failed create. An unnumbered event cannot be replayed
// safely until a later acknowledgement supplies a new cursor.
func (a *AgentBackend) Events(ctx context.Context, run, after string, receive func(domain.AgentEvent) error) error {
	if !validRun(run) || receive == nil {
		return domain.ErrAgentRequest
	}
	if after == "" {
		after = "0-0"
	}
	attempts := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		terminal, err := a.stream(ctx, run, after, func(e domain.AgentEvent) error {
			if err := receive(e); err != nil {
				return err
			}
			after = e.ID
			attempts = 0
			return nil
		})
		if terminal != nil {
			return receive(*terminal)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if after == "" || attempts >= a.reconnects {
			return domain.ErrAgentInterrupted
		}
		attempts++
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(a.delay):
		}
	}
}

func (a *AgentBackend) stream(ctx context.Context, run, after string, receive func(domain.AgentEvent) error) (*domain.AgentEvent, error) {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	res, err := a.request(child, "/runs/"+url.PathEscape(run)+"/events/sse?after="+url.QueryEscape(after), nil, "text/event-stream")
	if errors.Is(err, domain.ErrAgentInterrupted) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); media != "text/event-stream" {
		return nil, domain.ErrAgentStream
	}
	reader := sse.NewReader(agentReader{res.Body, a.idle, cancel}, 16<<20)
	for {
		frame, err := reader.Next()
		if errors.Is(err, sse.ErrFrameLimit) {
			return nil, domain.ErrAgentStream
		}
		if err != nil {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		event, err := decodeAgentEvent(frame, run)
		if err != nil {
			return nil, err
		}
		if event.ID != "" && event.ID == after {
			continue
		}
		if event.Terminal() {
			return &event, nil
		}
		if err = receive(event); err != nil {
			return nil, err
		}
		after = event.ID
	}
}

func (a *AgentBackend) Allocate(ctx context.Context, in domain.AllocateAgentBinding) (domain.AgentAllocation, error) {
	if in.Tenant == "" || in.Agent == "" || in.Binding == "" || in.Workspace == "" {
		return domain.AgentAllocation{}, domain.ErrAgentRequest
	}
	ctx, cancel := context.WithTimeout(ctx, a.idle)
	defer cancel()
	res, err := a.request(ctx, "/execution-bindings", in, "application/json")
	if err != nil {
		return domain.AgentAllocation{}, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	var out domain.AgentAllocation
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &out) != nil || strings.TrimSpace(out.BindingRef) == "" || strings.TrimSpace(out.WorkspaceRef) == "" || in.Existing != "" && out.WorkspaceRef != in.Existing {
		return domain.AgentAllocation{}, domain.ErrAgentUnavailable
	}
	return out, nil
}

func (a *AgentBackend) Destroy(ctx context.Context, in domain.AgentAllocation, workspace bool) error {
	if in.BindingRef == "" || workspace && in.WorkspaceRef == "" {
		return domain.ErrAgentRequest
	}
	ctx, cancel := context.WithTimeout(ctx, a.idle)
	defer cancel()
	payload := map[string]any{"binding_ref": in.BindingRef, "destroy_workspace": workspace}
	if workspace {
		payload["workspace_ref"] = in.WorkspaceRef
	}
	res, err := a.request(ctx, "/execution-bindings/destroy", payload, "application/json")
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	return nil
}
