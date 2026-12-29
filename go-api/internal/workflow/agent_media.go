package workflow

import (
	"context"
	"strings"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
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

// ModelMedia is derived from the verified model callback. A file-delivery
// grant is intentionally narrower than permission to relay bytes to a model.
type ModelMedia struct {
	Native, Agent, Snapshot, Execution string
	Child                              *domain.ChildAccess
}

func (s *Service) mediaOwner(ctx context.Context, e domain.Execution, m ModelMedia, id string) (knowledge.Upload, func(string) (string, error), error) {
	native, err := uuid.Parse(m.Native)
	if err != nil || m.Child != nil {
		return knowledge.Upload{}, nil, domain.ErrCallFileDenied
	}
	launch, err := s.Runs.MediaLaunch(ctx, e.Owner.Principal(), native.String())
	if err != nil {
		return knowledge.Upload{}, nil, err
	}
	o, err := s.ReopenCallFile(ctx, launch, native.String(), "", true)
	if err != nil {
		return knowledge.Upload{}, nil, err
	}
	p := o.Parent
	if p.Agent != m.Agent || p.Config.Snapshot != m.Snapshot || p.Execution != m.Execution || p.WorkflowRun != e.Owner.Run ||
		p.Surface == "agent_app" && (p.Conversation != e.Owner.Conversation || p.Message != e.Message || p.Task != e.Task) {
		return knowledge.Upload{}, nil, domain.ErrCallFileDenied
	}
	u, err := s.CallContent(ctx, o, "tool_file", id)
	if err != nil || u.AgentRun != o.Native {
		return knowledge.Upload{}, nil, domain.ErrCallFileDenied
	}
	return u, s.callDownloadURI(o), nil
}

// ResolveAgentMedia operates on a detached callback payload. Ordinary prompt
// messages and provider-specific content pass through without reinterpretation.
func (s *Service) ResolveAgentMedia(ctx context.Context, e domain.Execution, m ModelMedia, messages []engine.Fields) error {
	f := s.files(domain.Job{Execution: e})
	if child := m.Child; child != nil {
		materials := s.materialLookup(child.Work, child.Files)
		f.CallLookup = func(ctx context.Context, method, id string) (knowledge.Upload, error) {
			if method == "tool_file" {
				u, err := f.Storage.Store.ToolFile(ctx, e.Owner.Tenant, id)
				if err != nil || u.AgentRun != "" {
					return knowledge.Upload{}, domain.ErrCallFileDenied
				}
			}
			return materials(ctx, method, id)
		}
	} else {
		f.RestoreTool = func(ctx context.Context, id string) (knowledge.Upload, func(string) (string, error), error) {
			return s.mediaOwner(ctx, e, m, id)
		}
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
