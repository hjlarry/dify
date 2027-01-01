package adapter

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

const maxExternalBody = 48 << 20

func (g *ExternalGateway) Exchange(ctx context.Context, c domain.Connection, token string, x domain.ExternalExchange) (domain.ExternalReceipt, error) {
	var receipt domain.ExternalReceipt
	if err := checkedInterface(c.Endpoint, c.Interface); err != nil {
		return receipt, domain.ErrExternalRequest
	}
	tenant, _ := c.Capabilities["remote_tenant"].(string)
	if tenant == "." || tenant == ".." || x.Task == "." || x.Task == ".." {
		return receipt, domain.ErrExternalRequest
	}
	required, _ := c.Capabilities["required_extensions"].([]any)
	trace := x.Trace && c.Capabilities["traceability_supported"] == true
	for _, ext := range required {
		if ext != domain.TraceabilityURI {
			return receipt, domain.ErrExternalRequest
		}
		trace = true
	}
	stream := false
	method, op := "POST", ""
	var body []byte
	switch x.Operation {
	case "dispatch":
		parts := make([]any, len(x.Parts))
		for i, part := range x.Parts {
			parts[i] = part
		}
		msg := map[string]any{"messageId": x.Message, "role": "ROLE_USER", "parts": parts}
		if x.Context != "" {
			msg["contextId"] = x.Context
		}
		if x.Task != "" {
			msg["taskId"] = x.Task
		}
		if !domain.ValidExternalResponse(map[string]any{"message": msg}) {
			return receipt, domain.ErrExternalRequest
		}
		data, err := json.Marshal(map[string]any{"message": msg, "configuration": map[string]any{"acceptedOutputModes": []string{}, "historyLength": 0, "returnImmediately": true}})
		if err != nil || len(data) > maxExternalBody {
			return receipt, domain.ErrExternalRequest
		}
		body = data
		stream = x.Task == "" && c.Capabilities["streaming"] == true
		op = "message:send"
		if stream {
			op = "message:stream"
		}
	case "poll", "cancel":
		if x.Task == "" {
			return receipt, domain.ErrExternalRequest
		}
		op = "tasks/" + url.PathEscape(x.Task)
		if x.Operation == "cancel" {
			op += ":cancel"
			body = []byte("{}")
		} else {
			method = "GET"
		}
	default:
		return receipt, domain.ErrExternalRequest
	}
	fail := func(code string, uncertain, retryable bool) (domain.ExternalReceipt, error) {
		return receipt, &domain.ExternalWireError{Code: code, Uncertain: uncertain && x.Operation == "dispatch", Retryable: retryable && method == "GET"}
	}
	response, err := g.request(ctx, method, operationURL(c.Interface, tenant, op), token, trace, stream, body)
	if err != nil {
		return fail("connection_failed", true, true)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		code := "remote_request_failed"
		switch status := response.StatusCode; {
		case status == 401:
			code = "authentication_failed"
		case status == 403:
			code = "permission_denied"
		case status == 429:
			code = "rate_limited"
		case status >= 300 && status < 400:
			code = "redirect_rejected"
		case x.Operation == "cancel":
			switch {
			case status == 405 || status == 501:
				code = "cancellation_unsupported"
			case status >= 500:
				code = "cancellation_unconfirmed"
			default:
				code = "cancellation_rejected"
			}
		case status == 404:
			code = "task_not_found"
		case status == 405 || status == 501:
			code = "unsupported_operation"
		}
		return fail(code, response.StatusCode >= 500, response.StatusCode == 429 || response.StatusCode >= 500)
	}
	if enc := response.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return fail("unsupported_content_encoding", true, false)
	}
	agentEndpoint := ""
	if x.AgentCall {
		agentEndpoint = c.Endpoint
	}
	if stream {
		if domain.ExternalMediaType(response.Header.Get("Content-Type")) != "text/event-stream" {
			return fail("invalid_content_type", true, false)
		}
		return externalStream(response.Body, token, agentEndpoint)
	}
	data, err := externalBody(response, maxExternalBody)
	if err != nil {
		return fail("invalid_response", true, false)
	}
	doc, err := strictObject(data)
	if err != nil {
		return fail("invalid_response", true, false)
	}
	if x.Operation != "dispatch" {
		doc = map[string]any{"task": doc}
	}
	if issue := externalMessageIssue(doc); issue != "" {
		return receipt, &domain.ExternalWireError{Code: "invalid_response", Uncertain: true, Issue: issue}
	}
	if !domain.ValidExternalResponse(doc) {
		return fail("invalid_response", true, false)
	}
	receipt, err = externalReceipt(doc, token, agentEndpoint)
	if err != nil {
		return fail("invalid_response", true, false)
	}
	if x.Task != "" && receipt.Task != x.Task {
		return fail("task_correlation_failed", false, false)
	}
	if x.Context != "" && receipt.Context != "" && x.Context != receipt.Context {
		return fail("context_correlation_failed", false, false)
	}
	return receipt, nil
}

func externalReceipt(doc map[string]any, token, agentEndpoint string) (domain.ExternalReceipt, error) {
	var receipt domain.ExternalReceipt
	if _, err := scrubExternal(doc, token); err != nil {
		return receipt, err
	}
	readTrace := func(m map[string]any, id string) {
		meta, _ := m["metadata"].(map[string]any)
		if v, ok := meta[domain.ExternalTraceMetadata]; ok {
			if message, ok := m["messageId"].(string); ok {
				id = message
			}
			receipt.Trace = append(receipt.Trace, domain.ExternalCarrier{Source: id, Payload: v})
		}
	}
	readTrace(doc, "response")
	if msg, ok := doc["message"].(map[string]any); ok {
		receipt.Context, _ = msg["contextId"].(string)
		if agentEndpoint != "" && msg["taskId"] != nil || msg["role"] != "ROLE_AGENT" || receipt.Context == "" || utf8.RuneCountInString(receipt.Context) > 512 {
			return receipt, domain.ErrExternalRequest
		}
		readTrace(msg, "message")
		receipt.State = "completed"
		id, _ := msg["messageId"].(string)
		if err := externalParts(&receipt, "message", "", "message:"+id, msg["parts"]); err != nil {
			return receipt, err
		}
		receipt.Tokens = externalUsage(msg, "message")
		return receipt, nil
	}
	task, ok := doc["task"].(map[string]any)
	if !ok {
		return receipt, domain.ErrExternalRequest
	}
	receipt.Task, _ = task["id"].(string)
	receipt.Context, _ = task["contextId"].(string)
	if receipt.Task == "" || utf8.RuneCountInString(receipt.Task) > 512 || utf8.RuneCountInString(receipt.Context) > 512 || receipt.Task == "." || receipt.Task == ".." {
		return receipt, domain.ErrExternalRequest
	}
	status, _ := task["status"].(map[string]any)
	readTrace(task, "task")
	statusMessage, _ := status["message"].(map[string]any)
	readTrace(statusMessage, "status-message")
	state, _ := status["state"].(string)
	receipt.State = strings.ToLower(strings.TrimPrefix(state, "TASK_STATE_"))
	if agentEndpoint != "" {
		if err := externalCallAction(&receipt, statusMessage, agentEndpoint); err != nil {
			return receipt, err
		}
	}
	switch receipt.State {
	case "completed", "failed", "canceled", "rejected":
		receipt.Tokens = externalUsage(task, "task")
	}
	artifacts, _ := task["artifacts"].([]any)
	seen := map[string]bool{}
	for _, raw := range artifacts {
		item := raw.(map[string]any)
		key := item["artifactId"].(string)
		if seen[key] || utf8.RuneCountInString(key) > 512 {
			receipt.OutputError = "ambiguous_output"
			return receipt, nil
		}
		seen[key] = true
		readTrace(item, key)
		ext, _ := item["extensions"].([]any)
		parts := item["parts"].([]any)
		if slices.Contains(ext, any(domain.TraceabilityURI)) && traceParts(parts) {
			for i, p := range parts {
				receipt.Trace = append(receipt.Trace, domain.ExternalCarrier{Source: key + ":part:" + strconv.Itoa(i), Payload: p.(map[string]any)["data"]})
			}
			continue
		}
		if agentEndpoint == "" && receipt.State != "completed" {
			continue
		}
		name, _ := item["name"].(string)
		if err := externalParts(&receipt, key, name, "artifact:"+key, parts); err != nil {
			return receipt, err
		}
	}
	if agentEndpoint != "" && receipt.State == "completed" && statusMessage != nil {
		id, _ := statusMessage["messageId"].(string)
		var status domain.ExternalReceipt
		if err := externalParts(&status, "status", "", "status:"+id, statusMessage["parts"]); err != nil {
			return receipt, err
		}
		fallback := len(receipt.Parts) == 0
		for _, part := range status.Parts {
			if part.IsFile() && id != "" || !part.IsFile() && fallback {
				receipt.Parts = append(receipt.Parts, part)
			}
		}
	}
	return receipt, nil
}

func externalCallAction(r *domain.ExternalReceipt, m map[string]any, endpoint string) error {
	if m != nil && (m["role"] != "ROLE_AGENT" || m["taskId"] != nil && m["taskId"] != r.Task || m["contextId"] != nil && m["contextId"] != r.Context) {
		return domain.ErrExternalRequest
	}
	if r.State != "auth_required" && r.State != "input_required" {
		return nil
	}
	// Agent Calls persist the 1.21.1 wire spelling in both ledgers.
	r.State = strings.ReplaceAll(r.State, "_", "-")
	var text []string
	parts, _ := m["parts"].([]any)
	for _, part := range parts {
		obj, _ := part.(map[string]any)
		if value, ok := obj["text"].(string); ok {
			text = append(text, value)
		}
	}
	q := []rune(strings.TrimSpace(strings.Join(text, "\n")))
	question := string(q[:min(2048, len(q))])
	meta, _ := m["metadata"].(map[string]any)
	if r.State == "input-required" {
		if question == "" {
			question = "The external Agent requests more input."
		}
		r.Action = map[string]any{"question": question}
		r.CanSupplement = r.Context != "" && meta["supplementSupported"] != false
	} else {
		if question == "" {
			question = "The external Agent requires authorization."
		}
		r.Action = map[string]any{"question": question, "path_available": false}
		link, _ := meta["authorizationUrl"].(string)
		if len(link) <= 2048 && !strings.Contains(link, "[REDACTED]") && checkedInterface(endpoint, link) == nil {
			r.Action["authorization_url"], r.Action["path_available"] = link, true
		}
	}
	return nil
}

func traceParts(parts []any) bool {
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		record, ok := p.(map[string]any)["data"].(map[string]any)
		if !ok || len(record) != 2 || record["trace_id"] == nil || record["steps"] == nil {
			return false
		}
	}
	return true
}

func externalParts(receipt *domain.ExternalReceipt, key, name, group string, raw any) error {
	parts, _ := raw.([]any)
	for i, v := range parts {
		p := v.(map[string]any)
		count := 0
		for _, k := range []string{"text", "data", "url", "raw"} {
			if val, ok := p[k]; ok {
				if val == nil && k != "data" {
					return domain.ErrExternalRequest
				}
				count++
			}
		}
		if count != 1 {
			return domain.ErrExternalRequest
		}
		if text, ok := p["text"].(string); ok {
			typ, _ := p["mediaType"].(string)
			if domain.ExternalMediaType(typ) == "application/json" {
				obj, err := strictObject([]byte(text))
				if err != nil {
					receipt.OutputError = "invalid_structured_output"
					if err == domain.ErrExternalAmbiguous {
						receipt.OutputError = "ambiguous_output"
					}
					return nil
				}
				p = map[string]any{"data": obj}
			}
		}
		receipt.Parts = append(receipt.Parts, domain.ExternalPart{Artifact: key, Group: group, Name: name, Index: i, Data: p})
	}
	return nil
}

func externalUsage(doc map[string]any, kind string) *int64 {
	meta, _ := doc["metadata"].(map[string]any)
	usage, _ := meta["usage"].(map[string]any)
	if _, ambiguous := usage["total_tokens"]; ambiguous {
		return nil
	}
	if scope, ok := usage["scope"]; ok && scope != "call" && scope != "invocation" && scope != kind {
		return nil
	}
	value, ok := usage["totalTokens"].(json.Number)
	if !ok {
		return nil
	}
	total, err := value.Int64()
	if err != nil || total < 0 {
		return nil
	}
	return &total
}

// Only return fixed diagnostics. Never pass a remote message through to a failure response.
func externalMessageIssue(doc map[string]any) string {
	msg, ok := doc["message"].(map[string]any)
	if !ok {
		return ""
	}
	for k, v := range doc {
		if k != "message" && (v != nil || k != "task" && k != "artifactUpdate" && k != "statusUpdate") {
			return ""
		}
	}
	context, _ := msg["contextId"].(string)
	role, present := msg["role"]
	switch {
	case context == "" && role != "ROLE_AGENT":
		return "message_context_id_and_role_invalid"
	case msg["contextId"] == nil:
		return "message_context_id_missing"
	case context == "":
		return "message_context_id_invalid"
	case !present:
		return "message_role_missing"
	case role != "ROLE_AGENT":
		return "message_role_invalid"
	}
	return ""
}
