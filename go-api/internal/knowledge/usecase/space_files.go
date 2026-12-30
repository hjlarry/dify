package usecase

import (
	"context"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

var fileResponses = map[string]string{
	"ls": "KnowledgeFSListResponse", "find": "KnowledgeFSListResponse",
	"tree": "KnowledgeFSTreeResponse", "grep": "KnowledgeFSGrepResponse",
	"cat": "KnowledgeFSCatResponse", "diff": "KnowledgeFSDiffResponse",
	"stat": "KnowledgeFSStatResponse",
}

func (s *Service) OpenSpaceFiles(ctx context.Context, tenant, account, control string, f domain.SpaceFileQuery) (domain.Object, error) {
	if s.ReadFiles == nil || s.Spaces == nil {
		return nil, domain.ErrSpaceDisabled
	}
	if uuid.Validate(control) != nil || fileResponses[f.Command] == "" {
		return nil, domain.ErrSpaceDenied
	}
	access := domain.SpaceAccess{
		SpacePrincipal: domain.SpacePrincipal{Caller: domain.Caller{Tenant: tenant, User: account, Role: "account"}, Channel: "interactive"},
		Control:        control, Operation: domain.FileOperation(f.Command), OpenFiles: true,
	}
	g, err := s.Spaces.grant(ctx, access)
	if err != nil {
		return nil, err
	}
	reply, err := s.ReadFiles(ctx, g, f)
	if err != nil {
		return nil, err
	}
	return fileResponse(f.Command, reply)
}

func fileResponse(command string, reply domain.Object) (domain.Object, error) {
	out, err := productResponse(fileResponses[command], reply)
	if err != nil {
		return nil, err
	}
	// An operational truncation can be terminal. Only a continuation token
	// promises that the caller can request another page.
	if cursor, ok := out["next_cursor"]; ok {
		out["next_page_token"], out["has_more"] = cursor, cursor != nil
		delete(out, "next_cursor")
	}
	for _, name := range []string{"items", "matches"} {
		if items, ok := out[name]; ok {
			out["data"] = items
			delete(out, name)
		}
	}
	return out, nil
}
