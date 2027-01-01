package domain

import (
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/traceid"
)

type ExternalTraceTarget struct {
	Kind, ID, Provider, Revision string
	Capture                      bool
	SourceAllowed                *bool
	TargetAllowed                bool
}

func (v ExternalRun) TraceInputs(secret string) map[string]any {
	var b strings.Builder
	var files []map[string]any
	for _, part := range v.Parts {
		if text, ok := part["text"].(string); ok {
			b.WriteString(text)
		}
		if ref, ok := part["fileRef"].(map[string]any); ok {
			// Never export a storage key, URL, file content or access grant.
			files = append(files, map[string]any{"filename": ref["filename"], "media_type": ref["media_type"]})
		}
	}
	values := map[string]any{"agent_task": b.String()}
	if len(files) > 0 {
		values["file_refs"] = files
	}
	return externalMap(externalContent(values, secret))
}

func externalContent(value any, secret string) any {
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil || len(data) > ExternalTraceMaxBytes {
		return nil
	}
	var input any
	if json.Unmarshal(data, &input) != nil {
		return nil
	}
	var redact func(any) any
	redact = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for key, item := range x {
				switch strings.ToLower(key) {
				case "storage_key", "url", "remote_url", "upload_file_id", "related_id", "file_id", "lease_id", "uri", "file_url", "preview_url", "sign", "nonce":
					delete(x, key)
					continue
				}
				if secret != "" && strings.Contains(key, secret) {
					delete(x, key)
					continue
				}
				x[key] = redact(item)
			}
		case []any:
			for i, item := range x {
				x[i] = redact(item)
			}
		case string:
			if secret != "" {
				return strings.ReplaceAll(x, secret, "[redacted]")
			}
		}
		return v
	}
	return externalTraceData(redact(input), 0)
}

func (s ExternalTraceRow) operationInput() any {
	if s.Kind == nil {
		return nil
	}
	field, kind := "requests", "agent_invocation"
	if *s.Kind == "tool" {
		field, kind = "parameters", "tool_invocation"
	}
	source := s.Raw
	if action, ok := source["step_action"]; ok {
		source = externalMap(externalMap(action)[kind])
	}
	return externalContent(source[field], "")
}

// Export only observed times and statuses. Incomplete steps and total-only
// token counts remain available to Console without inventing model usage.
func (v ExternalRun) TraceTree(target ExternalTraceTarget, record ExternalTraceRecord, inputs map[string]any, total *int64) TraceTree {
	logical := "external:" + v.ID
	key := traceid.Trace(ExternalDigest(logical + ":" + target.Kind + ":" + target.ID))
	tree := TraceTree{TraceID: hex.EncodeToString(key[:]), Session: &v.ID}
	root := TraceSpan{ID: TraceSpanID(logical), Name: "External Agent invocation", Kind: "agent", Start: v.Started, End: *v.Ended, Status: "error", Attributes: map[string]any{
		"dify.external.invocation_id": v.ID, "dify.external.agent_id": v.Agent, "dify.tenant_id": v.Owner.Tenant, "dify.external.local_state": v.State,
		"dify.external.remote_state": v.Remote, "dify.external.received_steps": len(record.Rows), "dify.external.capture.version": 1,
	}}
	if v.Owner.App != nil {
		root.Attributes["dify.app_id"] = *v.Owner.App
	}
	if total != nil {
		root.Attributes["a2a.reported_call_total_tokens"] = *total
		root.Attributes["dify.external.usage_revision"] = 1
	}
	if v.State == "succeeded" {
		root.Status = "ok"
	}
	reasons := []string{}
	if target.SourceAllowed != nil && !*target.SourceAllowed {
		reasons = append(reasons, "source_app_disabled")
	}
	if !target.TargetAllowed {
		reasons = append(reasons, "target_content_disabled")
	}
	capture := target.Capture && inputs != nil
	if capture {
		root.Inputs = inputs
		if v.Outputs != nil {
			root.Outputs = externalContent(v.Outputs, "")
		}
	} else if len(reasons) == 0 {
		reasons = append(reasons, "redaction_unavailable")
	}
	tree.Spans = []TraceSpan{root}
	admitted := map[string]string{}
	pending := make([]ExternalTraceRow, 0, len(record.Rows))
	for _, s := range record.Rows {
		if s.Start == nil || s.End == nil || s.End.Before(*s.Start) || s.Name == nil || s.Kind == nil || *s.Kind != "agent" && *s.Kind != "tool" {
			continue
		}
		if s.Error == nil {
			if s.Status == nil {
				continue
			}
			switch *s.Status {
			case "ok", "success", "succeeded", "completed", "error", "failed":
			default:
				continue
			}
		}
		pending = append(pending, s)
	}
	for len(pending) > 0 {
		wait := pending[:0]
		for _, s := range pending {
			parent := root.ID
			if s.ParentKey != nil {
				id, ok := admitted[*s.ParentKey]
				if !ok {
					wait = append(wait, s)
					continue
				}
				parent = id
			}
			span := TraceSpan{ID: TraceSpanID(logical + ":" + s.Key), Parent: &parent, Name: *s.Name, Kind: *s.Kind, Start: *s.Start, End: *s.End, Status: "ok",
				Attributes: map[string]any{"a2a.trace_id": s.Trace, "a2a.step_id": s.ID}}
			if s.Tokens != nil {
				span.Attributes["a2a.reported_total_tokens"] = *s.Tokens
			}
			if s.Error != nil || s.Status != nil && (*s.Status == "error" || *s.Status == "failed") {
				span.Status = "error"
			}
			if capture {
				span.Error = s.Error
				span.Inputs = s.operationInput()
			}
			tree.Spans = append(tree.Spans, span)
			admitted[s.Key] = span.ID
		}
		if len(wait) == len(pending) {
			break
		}
		pending = wait
	}
	status := "metadata_only"
	if capture {
		status = "content_included"
		if encoded, err := json.Marshal(tree); err != nil || len(encoded) > ExternalTraceMaxBytes-512 {
			status = "metadata_only"
			reasons = []string{"payload_budget_exceeded"}
			for i := range tree.Spans {
				v := &tree.Spans[i]
				v.Inputs, v.Outputs, v.Error = nil, nil, nil
			}
		}
	}
	root.Attributes["dify.external.capture.status"] = status
	root.Attributes["dify.external.capture.reasons"] = reasons
	return tree
}
