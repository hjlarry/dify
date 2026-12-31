package conversation

import (
	"context"
	"errors"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var (
	ErrNoInspector     = errors.New("the Binding file inspector is not available (Agent backend not configured)")
	ErrSandboxDownload = errtext.New("Binding file could not be converted to a download URL")
)

func (s *Service) InspectSandbox(ctx context.Context, caller domain.SandboxCaller, op, path string) (any, error) {
	binding, err := s.Store.SandboxBinding(ctx, caller)
	if err != nil {
		return nil, err
	}
	if op == "info" {
		return object{"workspace_cwd": "."}, nil
	}
	if s.Workflows == nil || s.Workflows.AgentInspector == nil {
		return nil, ErrNoInspector
	}
	backend := s.Workflows.AgentInspector
	switch op {
	case "list":
		return backend.ListBindingFiles(ctx, binding.Ref, path)
	case "read":
		return backend.ReadBindingFile(ctx, binding.Ref, path)
	case "download":
		ref, err := backend.DownloadBindingFile(ctx, binding.Ref, path, caller.Identity(binding))
		if err != nil {
			return nil, err
		}
		files := s.Workflows.Knowledge
		if files == nil || files.Files.Store == nil {
			return nil, ErrSandboxDownload
		}
		result, err := s.AgentDownload(ctx, domain.AgentDownload{Tenant: caller.Tenant, Role: "account", User: caller.User, Origin: "debugger", Frontend: true, File: domain.FileMapping{Method: "tool_file", Reference: ref}})
		if err != nil {
			return nil, ErrSandboxDownload
		}
		uri, _ := result["download_uri"].(string)
		u, err := url.Parse(uri)
		if err != nil || uri == "" {
			return nil, ErrSandboxDownload
		}
		q := u.Query()
		q.Set("as_attachment", "true")
		u.RawQuery = q.Encode()
		return object{"url": u.String()}, nil
	default:
		return nil, run.ErrAgentRequest
	}
}
