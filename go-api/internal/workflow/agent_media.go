package workflow

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func mediaMIME(value string) string {
	raw, _, _ := strings.Cut(value, ";")
	normalized := strings.ToLower(strings.TrimSpace(raw))
	switch normalized {
	case "image/jpg":
		return "image/jpeg"
	case "audio/mp3", "audio/mpeg3":
		return "audio/mpeg"
	case "audio/x-wav", "audio/wave":
		return "audio/wav"
	case "audio/x-flac":
		return "audio/flac"
	case "audio/x-aac":
		return "audio/aac"
	case "application/x-pdf":
		return "application/pdf"
	}
	return normalized
}

// ResolveAgentMedia operates on a detached callback payload. Ordinary prompt
// messages and provider-specific content pass through without reinterpretation.
func (s *Service) ResolveAgentMedia(ctx context.Context, e domain.Execution, child *domain.ChildAccess, messages []engine.Fields) error {
	f := s.files(domain.Job{Execution: e})
	if child != nil {
		f.CallLookup = s.materialLookup(child.Work, child.Files)
	}
	media := nodes.PromptMedia{Loader: f}
	for _, msg := range messages {
		if msg == nil {
			return domain.ErrAgentRequest
		}
		parts, _ := msg["content"].([]any)
		for i, raw := range parts {
			item, _ := raw.(engine.Fields)
			value, _ := item["url"].(string)
			managed, ok := strings.CutPrefix(value, "dify-file://")
			if !ok {
				continue
			}
			method, ref, _ := strings.Cut(managed, "/")
			id := (engine.File{Reference: ref}).RelatedID()
			if (method != "tool_file" && method != "local_file" && method != "datasource_file") || uuid.Validate(id) != nil || ref != engine.FileReference(id) {
				return domain.ErrAgentRequest
			}
			file, err := f.Resolve(ctx, engine.Fields{"transfer_method": method, "reference": ref}, false)
			if err != nil {
				return domain.ErrAgentRequest
			}
			mime, _ := item["mime_type"].(string)
			format, _ := item["format"].(string)
			detail, _ := item["detail"].(string)
			requested, stored := mediaMIME(mime), mediaMIME(file.MIMEType)
			kind, sub, ok := strings.Cut(requested, "/")
			if kind != "audio" && kind != "image" && kind != "video" {
				kind = "document"
			}
			if !ok || sub == "" || kind != item["type"] || format == "" || strings.ContainsAny(format, "/\\\x00") || stored != "" && stored != "application/octet-stream" && requested != stored {
				return domain.ErrAgentRequest
			}
			if method == "datasource_file" {
				file.TransferMethod = "local_file"
			}
			file.MIMEType, file.Extension, file.Type = mime, "."+format, kind
			converted, err := media.Part(ctx, file, detail)
			if err != nil {
				return domain.ErrAgentRequest
			}
			parts[i] = converted
		}
	}
	return nil
}
